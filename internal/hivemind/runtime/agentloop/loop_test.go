package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/kiosk404/echoryn/internal/hivemind/kernel"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/llmstream"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/sessionlog"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/toolreg"
)

type scriptedStep struct {
	res StepResult
	err error
}

type scriptedExecutor struct {
	steps []scriptedStep
	i     int
	check func(StepRequest)
}

func (s *scriptedExecutor) Step(_ context.Context, req StepRequest) (StepResult, error) {
	if s.check != nil {
		s.check(req)
	}
	if s.i >= len(s.steps) {
		return StepResult{}, errors.New("script exhausted")
	}
	st := s.steps[s.i]
	s.i++
	return st.res, st.err
}

func echoTool(t *testing.T) *toolreg.Pipeline {
	t.Helper()
	reg := toolreg.NewRegistry()
	if _, err := reg.Register(toolreg.Definition{
		Name:   "echo",
		Schema: json.RawMessage(`{"type":"object"}`),
		Execute: func(_ context.Context, args json.RawMessage, _ toolreg.CallContext) (toolreg.Result, error) {
			return toolreg.Result{Content: "echo:" + string(args)}, nil
		},
	}); err != nil {
		t.Fatalf("register echo: %v", err)
	}
	return toolreg.NewPipeline(reg)
}

func toolCallStep() scriptedStep {
	return scriptedStep{res: StepResult{
		Message: llmstream.Message{
			Role: llmstream.RoleAssistant,
			Blocks: []llmstream.Block{{
				Type:     llmstream.BlockToolCall,
				ToolCall: &llmstream.ToolCall{ID: "c1", Name: "echo", Args: json.RawMessage(`{"x":1}`)},
			}},
		},
		ToolCalls: []toolreg.Call{{ID: "c1", Name: "echo", Args: json.RawMessage(`{"x":1}`)}},
		Model:     "test",
	}}
}

func textStep(text string) scriptedStep {
	return scriptedStep{res: StepResult{Message: llmstream.Text(llmstream.RoleAssistant, text), Model: "test"}}
}

func eventTypes(events []sessionlog.Event) []sessionlog.EventType {
	out := make([]sessionlog.EventType, len(events))
	for i, ev := range events {
		out[i] = ev.Type
	}
	return out
}

func TestTurnWithToolCall(t *testing.T) {
	exec := &scriptedExecutor{
		steps: []scriptedStep{toolCallStep(), textStep("done")},
		check: func(req StepRequest) {
			if len(req.Tools) != 1 || req.Tools[0].Name != "echo" {
				t.Errorf("tools = %+v", req.Tools)
			}
		},
	}

	l := &Loop{
		Log:       sessionlog.NewLog(),
		Tools:     echoTool(t),
		Steps:     exec,
		MaxSteps:  5,
		SessionID: "s1",
	}

	res, err := l.Turn(context.Background(), []llmstream.Message{llmstream.Text(llmstream.RoleUser, "hi")})
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if res.Reason != sessionlog.ReasonCompleted || res.Steps != 2 || res.Turn != 1 {
		t.Fatalf("result = %+v", res)
	}

	want := []sessionlog.EventType{
		sessionlog.TurnStart, sessionlog.UserMessage,
		sessionlog.StepStart, sessionlog.AssistantMessage, sessionlog.ToolCall, sessionlog.ToolResult, sessionlog.StepEnd,
		sessionlog.StepStart, sessionlog.AssistantMessage, sessionlog.StepEnd,
		sessionlog.TurnEnd,
	}
	if got := eventTypes(l.Log.Events()); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %v\nwant   = %v", got, want)
	}

	msgs, err := sessionlog.DeriveMessages(l.Log.Events())
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 {
		t.Fatalf("derived = %d messages", len(msgs))
	}
	if msgs[1].Role != llmstream.RoleAssistant || msgs[2].Role != llmstream.RoleTool || msgs[3].Text() != "done" {
		t.Errorf("derived roles = %v,%v,%v,%v", msgs[0].Role, msgs[1].Role, msgs[2].Role, msgs[3].Role)
	}
	if msgs[2].Text() != `echo:{"x":1}` || msgs[2].ToolCallID != "c1" {
		t.Errorf("tool result = %+v", msgs[2])
	}
}

func TestTurnDerivesBeforeEachStep(t *testing.T) {
	log := sessionlog.NewLog()
	var seen []int
	exec := &scriptedExecutor{
		steps: []scriptedStep{toolCallStep(), textStep("done")},
		check: func(req StepRequest) {
			seen = append(seen, len(req.Messages))

			// I3: the request is exactly the log's derived history.
			want, err := sessionlog.DeriveMessages(log.Events())
			if err != nil {
				t.Fatalf("DeriveMessages: %v", err)
			}
			if !reflect.DeepEqual(req.Messages, want) {
				t.Errorf("request history != derived history:\nreq  = %+v\nwant = %+v", req.Messages, want)
			}
		},
	}
	l := &Loop{Log: log, Tools: echoTool(t), Steps: exec, MaxSteps: 5}
	if _, err := l.Turn(context.Background(), []llmstream.Message{llmstream.Text(llmstream.RoleUser, "hi")}); err != nil {
		t.Fatal(err)
	}
	// Step 1 sees only the user message; step 2 sees user + assistant + tool result.
	if !reflect.DeepEqual(seen, []int{1, 3}) {
		t.Errorf("messages per step = %v", seen)
	}
}

func TestTurnMaxStepsPairsEveryCall(t *testing.T) {
	exec := &scriptedExecutor{steps: []scriptedStep{toolCallStep(), toolCallStep(), toolCallStep()}}
	l := &Loop{Log: sessionlog.NewLog(), Tools: echoTool(t), Steps: exec, MaxSteps: 2}

	res, err := l.Turn(context.Background(), []llmstream.Message{llmstream.Text(llmstream.RoleUser, "loop")})
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if res.Reason != sessionlog.ReasonMaxSteps || res.Steps != 2 {
		t.Fatalf("result = %+v", res)
	}
	if missing := sessionlog.MissingToolResults(l.Log.Events()); len(missing) != 0 {
		t.Errorf("unpaired calls: %+v", missing)
	}
}

func TestTurnStepFailureBecomesAttempt(t *testing.T) {
	exec := &scriptedExecutor{steps: []scriptedStep{{err: errors.New("provider down")}}}
	l := &Loop{Log: sessionlog.NewLog(), Tools: echoTool(t), Steps: exec, MaxSteps: 5}

	res, err := l.Turn(context.Background(), []llmstream.Message{llmstream.Text(llmstream.RoleUser, "hi")})
	if err != nil {
		t.Fatalf("Turn returned error: %v", err)
	}
	if res.Reason != sessionlog.ReasonAborted || res.Steps != 1 {
		t.Fatalf("result = %+v", res)
	}

	types := eventTypes(l.Log.Events())
	found := false
	for _, typ := range types {
		if typ == sessionlog.AssistantAttempt {
			found = true
		}
	}
	if !found {
		t.Errorf("no assistant/attempt logged: %v", types)
	}

	msgs, err := sessionlog.DeriveMessages(l.Log.Events())
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Role != llmstream.RoleUser {
		t.Errorf("derived = %+v", msgs)
	}
}

func TestTurnPreStepRejection(t *testing.T) {
	bus := kernel.NewContext()
	bus.OnWaterfall(PreStepEvent, func(context.Context, kernel.Event, func() (any, error)) (any, error) {
		return nil, errors.New("blocked by policy")
	})

	l := &Loop{Log: sessionlog.NewLog(), Tools: echoTool(t), Steps: &scriptedExecutor{steps: []scriptedStep{textStep("never")}}, Bus: bus}
	res, err := l.Turn(context.Background(), []llmstream.Message{llmstream.Text(llmstream.RoleUser, "hi")})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reason != sessionlog.ReasonRejected || res.Steps != 0 {
		t.Fatalf("result = %+v", res)
	}

	want := []sessionlog.EventType{sessionlog.TurnStart, sessionlog.UserMessage, sessionlog.TurnEnd}
	if got := eventTypes(l.Log.Events()); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %v", got)
	}
}

func TestTurnEmitsEventsOnBus(t *testing.T) {
	bus := kernel.NewContext()
	counts := map[string]int{}
	for _, name := range []string{"turn/start", "step/start", "tool/call", "tool/result", "turn/end"} {
		name := name
		bus.On(name, func(context.Context, kernel.Event) error {
			counts[name]++
			return nil
		})
	}

	l := &Loop{
		Log:   sessionlog.NewLog(),
		Tools: echoTool(t),
		Steps: &scriptedExecutor{steps: []scriptedStep{toolCallStep(), textStep("done")}},
		Bus:   bus,
	}
	if _, err := l.Turn(context.Background(), []llmstream.Message{llmstream.Text(llmstream.RoleUser, "hi")}); err != nil {
		t.Fatal(err)
	}

	want := map[string]int{"turn/start": 1, "step/start": 2, "tool/call": 1, "tool/result": 1, "turn/end": 1}
	for name, n := range want {
		if counts[name] != n {
			t.Errorf("%s emitted %d times, want %d", name, counts[name], n)
		}
	}
}

func TestTurnRequiresDependencies(t *testing.T) {
	if _, err := (&Loop{}).Turn(context.Background(), nil); err == nil {
		t.Error("Turn without log succeeded")
	}
	if _, err := (&Loop{Log: sessionlog.NewLog()}).Turn(context.Background(), nil); err == nil {
		t.Error("Turn without executor succeeded")
	}
}

func TestTurnWithoutToolsStillPairsResults(t *testing.T) {
	l := &Loop{Log: sessionlog.NewLog(), Steps: &scriptedExecutor{steps: []scriptedStep{toolCallStep(), textStep("ok")}}}
	if _, err := l.Turn(context.Background(), []llmstream.Message{llmstream.Text(llmstream.RoleUser, "hi")}); err != nil {
		t.Fatal(err)
	}
	msgs, err := sessionlog.DeriveMessages(l.Log.Events())
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 || !msgs[2].IsError {
		t.Errorf("derived = %+v", msgs)
	}
}

func TestTurnCanceledBeforeStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	l := &Loop{Log: sessionlog.NewLog(), Steps: &scriptedExecutor{steps: []scriptedStep{textStep("never")}}}
	res, err := l.Turn(ctx, []llmstream.Message{llmstream.Text(llmstream.RoleUser, "hi")})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reason != sessionlog.ReasonAborted || res.Steps != 0 {
		t.Fatalf("result = %+v", res)
	}
	want := []sessionlog.EventType{sessionlog.TurnStart, sessionlog.UserMessage, sessionlog.TurnEnd}
	if got := eventTypes(l.Log.Events()); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %v", got)
	}
}

func TestTurnUsesMessageToolCalls(t *testing.T) {
	// The executor populates only the message blocks, not StepResult.ToolCalls.
	step := scriptedStep{res: StepResult{Message: llmstream.Message{
		Role: llmstream.RoleAssistant,
		Blocks: []llmstream.Block{{
			Type:     llmstream.BlockToolCall,
			ToolCall: &llmstream.ToolCall{ID: "c2", Name: "echo", Args: json.RawMessage(`{"x":1}`)},
		}},
	}}}
	l := &Loop{
		Log:   sessionlog.NewLog(),
		Tools: echoTool(t),
		Steps: &scriptedExecutor{steps: []scriptedStep{step, textStep("ok")}},
	}
	if _, err := l.Turn(context.Background(), []llmstream.Message{llmstream.Text(llmstream.RoleUser, "hi")}); err != nil {
		t.Fatal(err)
	}
	if missing := sessionlog.MissingToolResults(l.Log.Events()); len(missing) != 0 {
		t.Errorf("unpaired calls: %+v", missing)
	}
	msgs, err := sessionlog.DeriveMessages(l.Log.Events())
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 || msgs[2].Role != llmstream.RoleTool || msgs[2].Text() != `echo:{"x":1}` {
		t.Errorf("derived = %+v", msgs)
	}
}

func TestTurnDeriveFailureEndsTurn(t *testing.T) {
	log, err := sessionlog.NewLogFrom([]sessionlog.Event{
		{Seq: 0, Time: 1, Type: sessionlog.AssistantMessage},
	})
	if err != nil {
		t.Fatalf("NewLogFrom: %v", err)
	}

	l := &Loop{Log: log, Steps: &scriptedExecutor{steps: []scriptedStep{textStep("x")}}}
	res, turnErr := l.Turn(context.Background(), []llmstream.Message{llmstream.Text(llmstream.RoleUser, "hi")})
	if turnErr == nil {
		t.Fatal("Turn succeeded with an undecodable log")
	}
	if res.Reason != sessionlog.ReasonError {
		t.Errorf("result = %+v", res)
	}

	events := log.Events()
	last := events[len(events)-1]
	if last.Type != sessionlog.TurnEnd {
		t.Errorf("last event = %s", last.Type)
	}
}
