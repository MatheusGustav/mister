package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/MatheusGustav/mister/internal/provider"
	"github.com/MatheusGustav/mister/internal/safe"
	"github.com/MatheusGustav/mister/internal/tool"
)

func TestAgent_Run_PanicEndsOnlyTheTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Settings{}, func(n int, _ provider.Request) (*provider.Response, error) {
		if n == 0 {
			panic("resposta impossível")
		}
		return say("voltei"), nil
	})

	_, err := h.agent.Run(context.Background(), "primeira")
	var broke *safe.Panic
	if !errors.As(err, &broke) {
		t.Fatalf("erro = %v, quero um *safe.Panic", err)
	}
	if !strings.Contains(err.Error(), "resposta impossível") {
		t.Errorf("o erro não diz o que quebrou: %v", err)
	}

	got, err := h.agent.Run(context.Background(), "segunda")
	if err != nil {
		t.Fatalf("o agente não voltou depois do panic: %v", err)
	}
	if got != "voltei" {
		t.Errorf("resposta = %q, quero voltei", got)
	}
}

func TestAgent_Run_PanicAnswersTheCallsLeftOpen(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Settings{}, func(n int, _ provider.Request) (*provider.Response, error) {
		if n == 0 {
			return use(toolUse{id: "t1", name: "eco", input: map[string]any{}}), nil
		}
		return say("fim"), nil
	}, simpleTool("eco", false, func(context.Context) tool.Result { return tool.OK("ok") }))
	// The search after the round of tools breaks: the call is already in the
	// history and its result is not.
	h.agent.recall = func(_ context.Context, text string, _ map[string]bool) (string, []string) {
		if strings.HasPrefix(text, "eco") {
			panic("busca quebrada")
		}
		return "", nil
	}

	if _, err := h.agent.Run(context.Background(), "vai"); err == nil {
		t.Fatal("o turno não falhou com o panic")
	}
	history := h.agent.snapshot()
	last := history[len(history)-1]
	if last.Role != provider.RoleUser || len(last.Blocks) != 1 {
		t.Fatalf("a conversa não foi reparada: última mensagem %+v", last)
	}
	if b := last.Blocks[0]; b.Type != provider.BlockToolResult || b.ToolUseID != "t1" || !b.IsError {
		t.Errorf("resposta de reparo inesperada: %+v", b)
	}
	journal := h.journal.appends[len(h.journal.appends)-1]
	if journal.Role != provider.RoleUser || journal.Blocks[0].ToolUseID != "t1" {
		t.Error("o reparo não foi gravado no diário")
	}
}

func TestAgent_Run_PanicInAParallelCallFailsOnlyThatCall(t *testing.T) {
	t.Parallel()
	reader := func(context.Context) tool.Result { return tool.OK("lido") }
	h := newHarness(t, Settings{}, func(n int, _ provider.Request) (*provider.Response, error) {
		if n == 0 {
			return use(
				toolUse{id: "1", name: "ler_a", input: map[string]any{}},
				toolUse{id: "2", name: "ler_b", input: map[string]any{}},
			), nil
		}
		return say("fim"), nil
	}, simpleTool("ler_a", true, reader), simpleTool("ler_b", true, reader))
	// The hook runs in the goroutine of the call, outside the recover of the
	// tool itself.
	h.agent.hooks.OnToolCall = func(_ string, call tool.Call) {
		if call.Name == "ler_b" {
			panic("hook quebrado")
		}
	}

	got, err := h.agent.Run(context.Background(), "vai")
	if err != nil {
		t.Fatalf("o turno falhou por causa de uma chamada: %v", err)
	}
	if got != "fim" {
		t.Errorf("resposta = %q, quero fim", got)
	}
	blocks := h.provider.request(1).Messages[2].Blocks
	if blocks[0].IsError || blocks[0].Text != "lido" {
		t.Errorf("a chamada boa foi afetada: %+v", blocks[0])
	}
	if !blocks[1].IsError || !strings.Contains(blocks[1].Text, "hook quebrado") {
		t.Errorf("a chamada que quebrou não virou erro: %+v", blocks[1])
	}
}
