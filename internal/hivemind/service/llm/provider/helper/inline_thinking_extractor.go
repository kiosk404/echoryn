package helper

import (
	"context"
	"strings"
	"sync"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// InlineThinkingExtractor wraps a ChatModel to extract thinking/reasoning content
// that is embedded inline in the Content field (common with vLLM + Qwen models)
// and moves it to the ReasoningContent field.
//
// Some LLM backends (notably vLLM serving Qwen models) return thinking content
// directly in the `content` field instead of a separate `reasoning_content` field.
// This wrapper detects and extracts such inline thinking content, enabling
// consistent handling across all providers.
//
// Supported formats (in priority order):
//
// Format 1 — XML think tags (Qwen3 standard via vLLM):
//
//	<think>
//	...reasoning content...
//	</think>
//
//	Final answer here.
//
// Format 2 — "Thinking Process:" text marker (legacy):
//
//	Thinking Process:
//
//	1.  **Analyze the Request:**
//	    ...
//
//	[Final answer starts here]
//
// The wrapper uses a state machine to track parsing state across chunks,
// ensuring correct extraction even when the content is streamed.
type InlineThinkingExtractor struct {
	inner model.BaseChatModel

	// State for streaming extraction (per-stream instance).
	// Each call to Stream() creates a fresh extractor instance.
}

// Compile-time interface checks.
var (
	_ model.BaseChatModel        = (*InlineThinkingExtractor)(nil)
	_ model.ToolCallingChatModel = (*InlineThinkingExtractor)(nil)
)

// Thinking format markers.
const (
	thinkOpenTag          = "<think>"
	thinkCloseTag         = "</think>"
	thinkingProcessMarker = "Thinking Process:"
)

// NewInlineThinkingExtractor wraps a ChatModel with inline thinking extraction.
// If inner is nil, returns nil.
func NewInlineThinkingExtractor(inner model.BaseChatModel) model.BaseChatModel {
	if inner == nil {
		return nil
	}
	return &InlineThinkingExtractor{inner: inner}
}

// Generate calls the inner model's Generate and extracts thinking from the response.
func (m *InlineThinkingExtractor) Generate(ctx context.Context, messages []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	resp, err := m.inner.Generate(ctx, messages, opts...)
	if err != nil {
		return nil, err
	}
	return extractFromMessage(resp), nil
}

// Stream calls the inner model's Stream and extracts thinking from each chunk.
func (m *InlineThinkingExtractor) Stream(ctx context.Context, messages []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	sr, err := m.inner.Stream(ctx, messages, opts...)
	if err != nil {
		return nil, err
	}

	// Create a new extractor for this stream session.
	extractor := newStreamExtractor()

	// Transform the stream to extract thinking content.
	return schema.StreamReaderWithConvert(sr, func(msg *schema.Message) (*schema.Message, error) {
		return extractor.processChunk(msg), nil
	}), nil
}

// WithTools delegates to the inner model's WithTools if it supports ToolCallingChatModel.
func (m *InlineThinkingExtractor) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	if tcm, ok := m.inner.(model.ToolCallingChatModel); ok {
		bound, err := tcm.WithTools(tools)
		if err != nil {
			return nil, err
		}
		return &InlineThinkingExtractor{inner: bound}, nil
	}
	return m, nil
}

// ---------------------------------------------------------------------------
// Non-streaming extraction (used by Generate)
// ---------------------------------------------------------------------------

// extractFromMessage extracts thinking content from a complete message.
func extractFromMessage(msg *schema.Message) *schema.Message {
	if msg == nil || msg.Content == "" {
		return msg
	}

	// If ReasoningContent is already populated (model/provider natively supports it),
	// don't try to extract from Content.
	if msg.ReasoningContent != "" {
		return msg
	}

	content := msg.Content

	// Priority 1: Try <think>...</think> tag extraction.
	if result := extractThinkTags(content, msg); result != nil {
		return result
	}

	// Priority 2: Try "Thinking Process:" marker extraction.
	if result := extractThinkingProcessMarker(content, msg); result != nil {
		return result
	}

	// No thinking content detected.
	return msg
}

// extractThinkTags extracts thinking from <think>...</think> XML tags.
func extractThinkTags(content string, original *schema.Message) *schema.Message {
	openIdx := strings.Index(content, thinkOpenTag)
	if openIdx == -1 {
		return nil
	}

	closeIdx := strings.Index(content, thinkCloseTag)
	if closeIdx == -1 {
		// Open tag found but no close tag — treat everything after open tag as reasoning.
		reasoning := content[openIdx+len(thinkOpenTag):]
		preContent := strings.TrimSpace(content[:openIdx])
		result := &schema.Message{
			ReasoningContent: strings.TrimSpace(reasoning),
		}
		if preContent != "" {
			result.Content = preContent
		}
		return result
	}

	// Extract reasoning between tags.
	reasoning := content[openIdx+len(thinkOpenTag) : closeIdx]

	// Extract answer after the close tag.
	answer := strings.TrimLeft(content[closeIdx+len(thinkCloseTag):], "\n\r")

	// Extract any content before the open tag.
	preContent := strings.TrimSpace(content[:openIdx])
	if preContent != "" {
		answer = preContent + "\n" + answer
	}

	return &schema.Message{
		Content:          answer,
		ReasoningContent: strings.TrimSpace(reasoning),
	}
}

// extractThinkingProcessMarker extracts thinking using the "Thinking Process:" text marker.
func extractThinkingProcessMarker(content string, original *schema.Message) *schema.Message {
	markerIdx := strings.Index(content, thinkingProcessMarker)
	if markerIdx == -1 {
		return nil
	}

	answerStart := findAnswerStartSimple(content)
	if answerStart == -1 {
		// No answer found, treat everything as reasoning.
		return &schema.Message{
			ReasoningContent: content,
		}
	}

	reasoning := content[:answerStart]
	answer := content[answerStart:]

	if markerIdx > 0 {
		reasoning = content[markerIdx:answerStart]
	}

	return &schema.Message{
		Content:          answer,
		ReasoningContent: strings.TrimRight(reasoning, "\n") + "\n",
	}
}

// findAnswerStartSimple is a simplified heuristic for non-streaming "Thinking Process:" extraction.
func findAnswerStartSimple(content string) int {
	markerIdx := strings.Index(content, thinkingProcessMarker)
	if markerIdx == -1 {
		return -1
	}
	afterMarker := content[markerIdx+len(thinkingProcessMarker):]

	// Strategy 1: Look for "Ready." marker.
	if idx := strings.Index(afterMarker, "Ready.\n"); idx != -1 {
		answerStart := markerIdx + len(thinkingProcessMarker) + idx + len("Ready.\n")
		for answerStart < len(content) && (content[answerStart] == '\n' || content[answerStart] == '\r') {
			answerStart++
		}
		if answerStart < len(content) {
			return answerStart
		}
	}

	// Strategy 2: Look for double newline followed by answer content.
	for i := 0; i < len(afterMarker)-1; i++ {
		if afterMarker[i] == '\n' && afterMarker[i+1] == '\n' {
			afterDouble := afterMarker[i+2:]
			for len(afterDouble) > 0 && (afterDouble[0] == '\n' || afterDouble[0] == '\r') {
				afterDouble = afterDouble[1:]
			}

			if len(afterDouble) == 0 {
				continue
			}

			firstChar := afterDouble[0]

			// Chinese characters indicate answer.
			if firstChar > 127 {
				answerStart := markerIdx + len(thinkingProcessMarker) + i + 2
				for answerStart < len(content) && (content[answerStart] == '\n' || content[answerStart] == '\r') {
					answerStart++
				}
				return answerStart
			}

			// Skip list items and indented content.
			if len(afterDouble) >= 2 && afterDouble[0] >= '0' && afterDouble[0] <= '9' && afterDouble[1] == '.' {
				continue
			}
			if firstChar == ' ' || firstChar == '\t' {
				continue
			}
			if firstChar == '*' || firstChar == '`' || firstChar == '#' || firstChar == '-' || firstChar == '>' {
				continue
			}

			// English letters indicate answer.
			if (firstChar >= 'A' && firstChar <= 'Z') || (firstChar >= 'a' && firstChar <= 'z') {
				answerStart := markerIdx + len(thinkingProcessMarker) + i + 2
				for answerStart < len(content) && (content[answerStart] == '\n' || content[answerStart] == '\r') {
					answerStart++
				}
				return answerStart
			}
		}
	}

	return -1
}

// ---------------------------------------------------------------------------
// Stream Extraction Logic
// ---------------------------------------------------------------------------

// thinkingFormat represents which thinking format was detected in the stream.
type thinkingFormat int

const (
	formatUnknown         thinkingFormat = iota
	formatThinkTags                      // <think>...</think>
	formatThinkingProcess                // "Thinking Process:"
)

// extractorState represents the state of the thinking extraction state machine.
type extractorState int

const (
	// stateIdle: waiting to determine if content contains thinking.
	stateIdle extractorState = iota
	// stateThinking: inside thinking content, collecting reasoning.
	stateThinking
	// stateAnswer: past thinking, now streaming answer content.
	stateAnswer
)

// streamExtractor maintains state for extracting thinking content from a stream.
type streamExtractor struct {
	mu          sync.Mutex
	state       extractorState
	format      thinkingFormat
	accumulated strings.Builder
}

// newStreamExtractor creates a new stream extractor instance.
func newStreamExtractor() *streamExtractor {
	return &streamExtractor{
		state:  stateIdle,
		format: formatUnknown,
	}
}

// processChunk processes a single stream chunk and returns the extracted message.
func (e *streamExtractor) processChunk(chunk *schema.Message) *schema.Message {
	if chunk == nil {
		return nil
	}

	// If ReasoningContent is already populated (provider natively supports it),
	// pass through without processing.
	if chunk.ReasoningContent != "" {
		return chunk
	}

	if chunk.Content == "" {
		return chunk
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	// Append to accumulated buffer.
	e.accumulated.WriteString(chunk.Content)
	fullText := e.accumulated.String()

	// Process based on current state.
	for {
		switch e.state {
		case stateIdle:
			result := e.processIdle(fullText)
			if result == nil {
				// processIdle returns nil in two cases:
				// 1. Need more data (state stays stateIdle).
				// 2. Found marker, no preContent (state changed to stateThinking).
				if e.state == stateThinking {
					// State changed, continue processing in thinking state.
					fullText = e.accumulated.String()
					continue
				}
				return &schema.Message{}
			}
			if e.state == stateThinking {
				fullText = e.accumulated.String()
				continue
			}
			e.accumulated.Reset()
			return result

		case stateThinking:
			result := e.processThinking(fullText)
			if result == nil {
				return &schema.Message{}
			}
			return result

		case stateAnswer:
			return e.processAnswer(chunk, fullText)
		}
	}
}

// processIdle handles the idle state - determining if content contains thinking.
func (e *streamExtractor) processIdle(fullText string) *schema.Message {
	// Priority 1: Check for <think> tag.
	if idx := strings.Index(fullText, thinkOpenTag); idx != -1 {
		e.state = stateThinking
		e.format = formatThinkTags

		preContent := strings.TrimRight(fullText[:idx], " \t\n\r")
		// Keep everything from <think> onwards in the buffer.
		e.accumulated.Reset()
		e.accumulated.WriteString(fullText[idx:])

		if preContent != "" {
			return &schema.Message{Content: preContent + "\n"}
		}
		return nil
	}

	// Priority 2: Check for "Thinking Process:" marker.
	if idx := strings.Index(fullText, thinkingProcessMarker); idx != -1 {
		e.state = stateThinking
		e.format = formatThinkingProcess

		preContent := strings.TrimRight(fullText[:idx], " \t\n\r")
		e.accumulated.Reset()
		e.accumulated.WriteString(fullText[idx:])

		if preContent != "" {
			return &schema.Message{Content: preContent + "\n"}
		}
		return nil
	}

	// No marker found yet. Check if we've buffered enough to decide.
	// We need to wait long enough to potentially see "<think>" (7 chars)
	// or "Thinking Process:" (18 chars). Use a conservative threshold.
	const detectThreshold = 40
	if len(fullText) >= detectThreshold {
		e.state = stateAnswer
		return &schema.Message{Content: fullText}
	}

	// Keep buffering.
	return nil
}

// processThinking handles the thinking state - collecting reasoning until answer starts.
func (e *streamExtractor) processThinking(fullText string) *schema.Message {
	switch e.format {
	case formatThinkTags:
		return e.processThinkingTags(fullText)
	case formatThinkingProcess:
		return e.processThinkingMarker(fullText)
	default:
		// Shouldn't reach here. Fall back to answer state.
		e.state = stateAnswer
		return &schema.Message{Content: fullText}
	}
}

// processThinkingTags handles extraction using <think>...</think> tags.
func (e *streamExtractor) processThinkingTags(fullText string) *schema.Message {
	// Look for the closing </think> tag.
	closeIdx := strings.Index(fullText, thinkCloseTag)
	if closeIdx == -1 {
		// Haven't seen close tag yet, keep buffering.
		return nil
	}

	// Found the close tag!
	// Extract reasoning: everything between <think> and </think>.
	openIdx := strings.Index(fullText, thinkOpenTag)
	var reasoningContent string
	if openIdx != -1 {
		reasoningContent = fullText[openIdx+len(thinkOpenTag) : closeIdx]
	} else {
		reasoningContent = fullText[:closeIdx]
	}

	// Extract answer: everything after </think>.
	answerContent := strings.TrimLeft(fullText[closeIdx+len(thinkCloseTag):], "\n\r")

	// Transition to answer state.
	e.state = stateAnswer
	e.accumulated.Reset()
	if answerContent != "" {
		e.accumulated.WriteString(answerContent)
	}

	return &schema.Message{
		Content:          answerContent,
		ReasoningContent: strings.TrimSpace(reasoningContent),
	}
}

// processThinkingMarker handles extraction using "Thinking Process:" marker.
func (e *streamExtractor) processThinkingMarker(fullText string) *schema.Message {
	answerStart := e.findAnswerStartForMarker(fullText)
	if answerStart == -1 {
		return nil
	}

	reasoningContent := fullText[:answerStart]
	answerContent := fullText[answerStart:]

	e.state = stateAnswer
	e.accumulated.Reset()
	e.accumulated.WriteString(answerContent)

	if !strings.Contains(reasoningContent, thinkingProcessMarker) {
		reasoningContent = thinkingProcessMarker + "\n" + reasoningContent
	}

	return &schema.Message{
		Content:          answerContent,
		ReasoningContent: strings.TrimRight(reasoningContent, "\n") + "\n",
	}
}

// processAnswer handles the answer state - all content is answer, pass through.
func (e *streamExtractor) processAnswer(chunk *schema.Message, fullText string) *schema.Message {
	e.accumulated.Reset()
	e.accumulated.WriteString(fullText)
	return chunk
}

// findAnswerStartForMarker attempts to find where the final answer begins
// using the "Thinking Process:" heuristic.
func (e *streamExtractor) findAnswerStartForMarker(fullText string) int {
	markerIdx := strings.Index(fullText, thinkingProcessMarker)
	if markerIdx == -1 {
		return -1
	}
	afterMarker := fullText[markerIdx+len(thinkingProcessMarker):]

	// Strategy 1: Look for "Ready." marker.
	if idx := strings.Index(afterMarker, "Ready.\n"); idx != -1 {
		answerStart := markerIdx + len(thinkingProcessMarker) + idx + len("Ready.\n")
		for answerStart < len(fullText) && (fullText[answerStart] == '\n' || fullText[answerStart] == '\r') {
			answerStart++
		}
		if answerStart < len(fullText) {
			return answerStart
		}
	}

	// Strategy 2: Look for </think> tag embedded within "Thinking Process:" content.
	// This handles the hybrid case: "Thinking Process:\n...\n</think>\n\nanswer"
	if idx := strings.Index(afterMarker, thinkCloseTag); idx != -1 {
		answerStart := markerIdx + len(thinkingProcessMarker) + idx + len(thinkCloseTag)
		for answerStart < len(fullText) && (fullText[answerStart] == '\n' || fullText[answerStart] == '\r') {
			answerStart++
		}
		if answerStart < len(fullText) {
			return answerStart
		}
	}

	// Strategy 3: Look for double newline followed by answer content.
	for i := 0; i < len(afterMarker)-1; i++ {
		if afterMarker[i] == '\n' && afterMarker[i+1] == '\n' {
			afterDouble := afterMarker[i+2:]
			for len(afterDouble) > 0 && (afterDouble[0] == '\n' || afterDouble[0] == '\r') {
				afterDouble = afterDouble[1:]
			}

			if len(afterDouble) == 0 {
				continue
			}

			firstChar := afterDouble[0]

			// Chinese characters indicate answer.
			if firstChar > 127 {
				answerStart := markerIdx + len(thinkingProcessMarker) + i + 2
				for answerStart < len(fullText) && (fullText[answerStart] == '\n' || fullText[answerStart] == '\r') {
					answerStart++
				}
				return answerStart
			}

			// Skip list items and indented content.
			if len(afterDouble) >= 2 && afterDouble[0] >= '0' && afterDouble[0] <= '9' && afterDouble[1] == '.' {
				continue
			}
			if len(afterDouble) >= 3 && afterDouble[0] >= '0' && afterDouble[0] <= '9' && afterDouble[1] >= '0' && afterDouble[1] <= '9' && afterDouble[2] == '.' {
				continue
			}
			if firstChar == ' ' || firstChar == '\t' {
				continue
			}
			if firstChar == '*' || firstChar == '`' || firstChar == '#' || firstChar == '-' || firstChar == '>' {
				continue
			}

			// English letters indicate answer.
			if (firstChar >= 'A' && firstChar <= 'Z') || (firstChar >= 'a' && firstChar <= 'z') {
				answerStart := markerIdx + len(thinkingProcessMarker) + i + 2
				for answerStart < len(fullText) && (fullText[answerStart] == '\n' || fullText[answerStart] == '\r') {
					answerStart++
				}
				return answerStart
			}
		}
	}

	return -1
}

// flush returns any remaining buffered content.
// Called at the end of a stream to ensure all content is emitted.
func (e *streamExtractor) flush(chunk *schema.Message) *schema.Message {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.state == stateAnswer {
		return chunk
	}

	if e.accumulated.Len() == 0 {
		return chunk
	}

	fullText := e.accumulated.String()
	e.accumulated.Reset()

	// If we're in thinking state at the end, treat all buffered content as reasoning.
	if e.state == stateThinking {
		// For tag format, extract reasoning between tags even without close tag.
		if e.format == formatThinkTags {
			openIdx := strings.Index(fullText, thinkOpenTag)
			if openIdx != -1 {
				return &schema.Message{
					ReasoningContent: strings.TrimSpace(fullText[openIdx+len(thinkOpenTag):]),
				}
			}
		}
		if strings.Contains(fullText, thinkingProcessMarker) {
			return &schema.Message{
				ReasoningContent: fullText,
			}
		}
	}

	// Otherwise, emit as regular content.
	if chunk == nil {
		return &schema.Message{Content: fullText}
	}

	result := *chunk
	result.Content = fullText
	return &result
}
