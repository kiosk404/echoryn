package helper

import (
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

// processStream simulates streaming and collects all output messages.
func processStream(extractor *streamExtractor, content string, chunkSize int) (contentParts []string, reasoningParts []string) {
	for i := 0; i < len(content); i += chunkSize {
		end := i + chunkSize
		if end > len(content) {
			end = len(content)
		}
		chunk := &schema.Message{Content: content[i:end]}
		output := extractor.processChunk(chunk)
		if output != nil {
			if output.Content != "" {
				contentParts = append(contentParts, output.Content)
			}
			if output.ReasoningContent != "" {
				reasoningParts = append(reasoningParts, output.ReasoningContent)
			}
		}
	}
	return
}

// collectStreamResults collects all content and reasoning from a stream simulation.
func collectStreamResults(extractor *streamExtractor, content string, chunkSize int) (allContent, allReasoning string) {
	contentParts, reasoningParts := processStream(extractor, content, chunkSize)
	lastOutput := extractor.flush(nil)

	allReasoning = strings.Join(reasoningParts, "")
	allContent = strings.Join(contentParts, "")
	if lastOutput != nil {
		if lastOutput.ReasoningContent != "" {
			allReasoning += lastOutput.ReasoningContent
		}
		if lastOutput.Content != "" {
			allContent += lastOutput.Content
		}
	}
	return
}

// ============================================================================
// Non-streaming tests (Generate path)
// ============================================================================

func TestExtractFromMessage_NoThinking(t *testing.T) {
	msg := &schema.Message{Content: "Just a normal response."}
	result := extractFromMessage(msg)

	if result.ReasoningContent != "" {
		t.Errorf("Expected no reasoning, got: %q", result.ReasoningContent)
	}
	if result.Content != msg.Content {
		t.Errorf("Expected content unchanged, got: %q", result.Content)
	}
}

func TestExtractFromMessage_AlreadyHasReasoning(t *testing.T) {
	msg := &schema.Message{
		Content:          "The answer.",
		ReasoningContent: "Some reasoning.",
	}
	result := extractFromMessage(msg)

	if result.Content != "The answer." {
		t.Errorf("Expected content unchanged, got: %q", result.Content)
	}
	if result.ReasoningContent != "Some reasoning." {
		t.Errorf("Expected reasoning unchanged, got: %q", result.ReasoningContent)
	}
}

func TestExtractFromMessage_ThinkTags(t *testing.T) {
	msg := &schema.Message{
		Content: "<think>\nLet me analyze this...\nStep 1: do X\nStep 2: do Y\n</think>\n\nThe final answer is 42.",
	}
	result := extractFromMessage(msg)

	if !strings.Contains(result.ReasoningContent, "Let me analyze this") {
		t.Errorf("Expected reasoning to contain thinking, got: %q", result.ReasoningContent)
	}
	if !strings.Contains(result.Content, "The final answer is 42") {
		t.Errorf("Expected content to contain answer, got: %q", result.Content)
	}
	if strings.Contains(result.Content, "<think>") || strings.Contains(result.Content, "</think>") {
		t.Errorf("Content should not contain think tags, got: %q", result.Content)
	}
}

func TestExtractFromMessage_ThinkTags_NoCloseTag(t *testing.T) {
	// Incomplete thinking (no close tag) should still extract reasoning.
	msg := &schema.Message{
		Content: "<think>\nStill thinking...",
	}
	result := extractFromMessage(msg)

	if result.ReasoningContent == "" {
		t.Error("Expected reasoning content to be extracted")
	}
	if strings.Contains(result.ReasoningContent, "<think>") {
		t.Errorf("Reasoning should not contain the <think> tag itself, got: %q", result.ReasoningContent)
	}
}

func TestExtractFromMessage_ThinkTags_RealWorldQwen3(t *testing.T) {
	// Simulate a real vLLM Qwen3.5 response with <think> tags.
	msg := &schema.Message{
		Content: `<think>
Thinking Process:

1.  **Analyze the Request:**
    *   Topic: "Why is the flower so red?"
    *   Constraint 1: Not the song.
    *   Constraint 2: Simple answer.
    *   Constraint 3: Under 100 Chinese characters.

2.  **Initial Knowledge Retrieval:**
    *   Photosynthesis usually doesn't relate directly to color.
    *   Pigments: Chlorophyll (green), Carotenoids (yellow/orange), Anthocyanins (red/purple).
    *   Flowers reflect the color of the petals while absorbing other colors.

3.  **Final Polish:**
    花儿呈现红色，因花瓣花青素选择性吸收绿蓝光，反射红光，故显红色。
    Check character count: 70. OK.

    Okay, generating response.
</think>

花儿呈现红色，因花瓣花青素选择性吸收绿蓝光，反射红光，故显红色。鲜艳色彩利于吸引昆虫传粉，辅助繁衍，是自然选择的结果。`,
	}
	result := extractFromMessage(msg)

	// Reasoning should contain the thinking process.
	if !strings.Contains(result.ReasoningContent, "Analyze the Request") {
		t.Errorf("Expected reasoning to contain thinking, got: %q", result.ReasoningContent)
	}

	// Content should only contain the answer.
	if !strings.Contains(result.Content, "花儿呈现红色") {
		t.Errorf("Expected content to contain answer, got: %q", result.Content)
	}

	// Content should NOT contain the thinking process.
	if strings.Contains(result.Content, "Analyze the Request") {
		t.Errorf("Content should not contain thinking process, got: %q", result.Content)
	}
	if strings.Contains(result.Content, "<think>") || strings.Contains(result.Content, "</think>") {
		t.Errorf("Content should not contain think tags, got: %q", result.Content)
	}
}

func TestExtractFromMessage_ThinkingProcessMarker(t *testing.T) {
	msg := &schema.Message{
		Content: "Thinking Process:\n\n1. Analysis.\n\nFinal answer.",
	}
	result := extractFromMessage(msg)

	if result.ReasoningContent == "" {
		t.Error("Expected reasoning content to be extracted")
	}
	if !strings.Contains(result.Content, "Final answer") {
		t.Errorf("Expected content to contain answer, got: %q", result.Content)
	}
}

// ============================================================================
// Streaming tests — <think> tag format
// ============================================================================

func TestStreamExtractor_ThinkTags_Basic(t *testing.T) {
	extractor := newStreamExtractor()

	content := "<think>\nLet me think about this...\n</think>\n\nThe answer is 42."
	allContent, allReasoning := collectStreamResults(extractor, content, 10)

	if !strings.Contains(allReasoning, "Let me think about this") {
		t.Errorf("Expected reasoning content, got: %q", allReasoning)
	}
	if !strings.Contains(allContent, "The answer is 42") {
		t.Errorf("Expected answer content, got: %q", allContent)
	}
}

func TestStreamExtractor_ThinkTags_LargeChunks(t *testing.T) {
	extractor := newStreamExtractor()

	content := "<think>\nStep 1: Analyze\nStep 2: Plan\nStep 3: Execute\n</think>\n\nHere is the result."
	allContent, allReasoning := collectStreamResults(extractor, content, 100)

	if !strings.Contains(allReasoning, "Step 1: Analyze") {
		t.Errorf("Expected reasoning content, got: %q", allReasoning)
	}
	if !strings.Contains(allContent, "Here is the result") {
		t.Errorf("Expected answer content, got: %q", allContent)
	}
}

func TestStreamExtractor_ThinkTags_SmallChunks(t *testing.T) {
	extractor := newStreamExtractor()

	// Very small chunks to stress-test the state machine.
	content := "<think>\nThinking...\n</think>\n\nAnswer here."
	allContent, allReasoning := collectStreamResults(extractor, content, 3)

	if !strings.Contains(allReasoning, "Thinking") {
		t.Errorf("Expected reasoning content, got: %q", allReasoning)
	}
	if !strings.Contains(allContent, "Answer here") {
		t.Errorf("Expected answer content, got: %q", allContent)
	}
}

func TestStreamExtractor_ThinkTags_RealWorldVLLM(t *testing.T) {
	// Simulate real vLLM streaming output with complex thinking.
	content := `<think>
Thinking Process:

1.  **Analyze the Request:**
    *   Topic: "Why is the flower so red?"
    *   Constraint 1: Not the song (已经是科学问题了).
    *   Constraint 2: Simple answer (简单回答).
    *   Constraint 3: Under 100 Chinese characters (100 字内).

2.  **Initial Knowledge Retrieval:**
    *   "Why are flowers red?" (Tactile/Biological context).
    *   Pigments: Chlorophyll (green), Carotenoids (yellow/orange), Anthocyanins (red/purple).

3.  **Drafting the Answer:**
    *   Draft 1: 花儿呈现红色，是因为花瓣中含有花青素或紅素（红素）。
    *   Characters: 花 儿 呈 现 红 色...
    *   Let's refine.

4.  **Final Polish:**
    花儿呈现红色，因花瓣花青素选择性吸收绿蓝光，反射红光，故显红色。
    Check character count: 70. OK.
    Okay, generating response.
</think>

花儿呈现红色，因花瓣花青素选择性吸收绿蓝光，反射红光，故显红色。鲜艳色彩利于吸引昆虫传粉，辅助繁衍，是自然选择的结果。`

	// Simulate streaming with various chunk sizes.
	for _, chunkSize := range []int{5, 15, 50, 200} {
		t.Run("", func(t *testing.T) {
			ext := newStreamExtractor()
			allContent, allReasoning := collectStreamResults(ext, content, chunkSize)

			// Reasoning should contain the thinking process.
			if !strings.Contains(allReasoning, "Analyze the Request") {
				t.Errorf("chunkSize=%d: Expected reasoning to contain thinking, got: %q",
					chunkSize, truncate(allReasoning, 100))
			}

			// Content should contain the answer.
			if !strings.Contains(allContent, "花儿呈现红色") {
				t.Errorf("chunkSize=%d: Expected content to contain answer, got: %q",
					chunkSize, truncate(allContent, 100))
			}

			// Content should NOT contain the thinking process.
			if strings.Contains(allContent, "Analyze the Request") {
				t.Errorf("chunkSize=%d: Content should not contain thinking process",
					chunkSize)
			}
		})
	}
}

func TestStreamExtractor_ThinkTags_NoCloseTagAtEnd(t *testing.T) {
	extractor := newStreamExtractor()

	// Simulate a stream that ends while still thinking (connection drop, etc.)
	content := "<think>\nStill thinking about this..."

	contentParts, reasoningParts := processStream(extractor, content, 10)

	// Flush at end of stream.
	lastOutput := extractor.flush(nil)

	allReasoning := strings.Join(reasoningParts, "")
	allContent := strings.Join(contentParts, "")
	if lastOutput != nil {
		if lastOutput.ReasoningContent != "" {
			allReasoning += lastOutput.ReasoningContent
		}
		if lastOutput.Content != "" {
			allContent += lastOutput.Content
		}
	}

	if !strings.Contains(allReasoning, "Still thinking") {
		t.Errorf("Expected reasoning from flush, got reasoning=%q content=%q",
			allReasoning, allContent)
	}
}

// ============================================================================
// Streaming tests — "Thinking Process:" marker format (legacy)
// ============================================================================

func TestStreamExtractor_NoThinking(t *testing.T) {
	extractor := newStreamExtractor()

	input := "This is a normal response without any thinking."
	output := extractor.processChunk(&schema.Message{Content: input})
	output = extractor.flush(output)

	if output.Content != input {
		t.Errorf("Expected content unchanged, got: %q", output.Content)
	}
	if output.ReasoningContent != "" {
		t.Errorf("Expected no reasoning content, got: %q", output.ReasoningContent)
	}
}

func TestStreamExtractor_ThinkingProcessMarker_RealWorld(t *testing.T) {
	extractor := newStreamExtractor()

	fullContent := `Thinking Process:

1.  **Analyze the Request:**
    - Topic: Why are flowers so red?
    - Constraint: Not the song, but a scientific question.
    - Constraint: Simple answer under 100 Chinese characters.

2.  **Identify the Scientific Principle:**
    - What causes red color? Anthocyanins and carotenoids.
    - Why red? Attract pollinators.
    
Wait, one last check. Is "绿蓝光" technically "green and blue"? Yes, cyan area.
Anthocyanin absorbs cyan and red pigments? No, anthocyanin is stable in vacuoles. At lower pH red, higher pH purple.
Basically, they absorb mostly all light except red (thus appearance is red).
Actually, anthocyanin absorbs green and blue strongly, reflecting red.
So "absorb green and blue" is correct.
So "绿蓝光" is fine.

    Okay, generating response.
</think>

花儿变红主要由花青素和类胡萝卜素等色素决定。它们选择性吸收光波，反射红光。红色醒目，能有效吸引昆虫和鸟类传粉，提高繁殖成功率。这是漫长的自然选择与适应环境的进化结果。`

	allContent, allReasoning := collectStreamResults(extractor, fullContent, 20)

	if !strings.Contains(allReasoning, "Thinking Process") {
		t.Errorf("Expected reasoning to contain 'Thinking Process', got: %q", truncate(allReasoning, 100))
	}
	if !strings.Contains(allContent, "花儿变红") {
		t.Errorf("Expected content to contain answer, got: %q", allContent)
	}
}

func TestStreamExtractor_WithReadyMarker(t *testing.T) {
	extractor := newStreamExtractor()

	content := `Thinking Process:

1. Step one.
2. Step two.

Ready.

This is the final answer.`

	allContent, allReasoning := collectStreamResults(extractor, content, 10)

	if !strings.Contains(allReasoning, "Thinking Process") {
		t.Errorf("Expected reasoning to contain marker, got: %q", allReasoning)
	}
	if !strings.Contains(allContent, "final answer") {
		t.Errorf("Expected content to contain answer, got: %q", allContent)
	}
}

func TestStreamExtractor_MultipleChunks(t *testing.T) {
	extractor := newStreamExtractor()

	chunks := []string{
		"Thinking",
		" Process:\n\n",
		"1. First step.\n",
		"2. Second step.\n\n",
		"The answer.",
	}

	var contentParts, reasoningParts []string
	for _, c := range chunks {
		output := extractor.processChunk(&schema.Message{Content: c})
		if output != nil {
			if output.Content != "" {
				contentParts = append(contentParts, output.Content)
			}
			if output.ReasoningContent != "" {
				reasoningParts = append(reasoningParts, output.ReasoningContent)
			}
		}
	}

	lastOutput := extractor.flush(nil)
	allReasoning := strings.Join(reasoningParts, "")
	allContent := strings.Join(contentParts, "")
	if lastOutput != nil {
		if lastOutput.ReasoningContent != "" {
			allReasoning += lastOutput.ReasoningContent
		}
		if lastOutput.Content != "" {
			allContent += lastOutput.Content
		}
	}

	if !strings.Contains(allReasoning, "Thinking Process") {
		t.Errorf("Expected reasoning marker, got: %q", allReasoning)
	}
	if !strings.Contains(allContent, "The answer") {
		t.Errorf("Expected answer in content, got: %q", allContent)
	}
}

func TestStreamExtractor_ChineseAnswer(t *testing.T) {
	extractor := newStreamExtractor()

	content := `Thinking Process:

分析用户请求...

这是中文答案。`

	allContent, allReasoning := collectStreamResults(extractor, content, 10)

	if !strings.Contains(allContent, "中文答案") {
		t.Errorf("Expected Chinese answer in content, got: %q", allContent)
	}
	_ = allReasoning
}

// ============================================================================
// Edge case tests
// ============================================================================

func TestStreamExtractor_NativeReasoningPassThrough(t *testing.T) {
	// If the provider already sets ReasoningContent, extractor should pass through.
	extractor := newStreamExtractor()

	chunk := &schema.Message{
		Content:          "Answer here.",
		ReasoningContent: "Native reasoning.",
	}
	output := extractor.processChunk(chunk)

	if output.Content != "Answer here." {
		t.Errorf("Expected content passthrough, got: %q", output.Content)
	}
	if output.ReasoningContent != "Native reasoning." {
		t.Errorf("Expected reasoning passthrough, got: %q", output.ReasoningContent)
	}
}

func TestStreamExtractor_EmptyChunk(t *testing.T) {
	extractor := newStreamExtractor()

	chunk := &schema.Message{Content: ""}
	output := extractor.processChunk(chunk)

	if output.Content != "" {
		t.Errorf("Expected empty content, got: %q", output.Content)
	}
}

func TestStreamExtractor_NilChunk(t *testing.T) {
	extractor := newStreamExtractor()

	output := extractor.processChunk(nil)
	if output != nil {
		t.Errorf("Expected nil output, got: %+v", output)
	}
}

// ============================================================================
// Helpers
// ============================================================================

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
