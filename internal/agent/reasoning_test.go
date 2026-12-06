package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/MatheusGustav/mister/internal/provider"
)

// thought is a reasoning block: the fake provider drops every opaque block.
var thought = provider.Block{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"thinking"}`)}

// thoughtful answers text after a reasoning block.
func thoughtful(text string) *provider.Response {
	resp := say(text)
	resp.Message.Blocks = append([]provider.Block{thought}, resp.Message.Blocks...)
	return resp
}

// countOpaque counts the reasoning blocks of a history.
func countOpaque(msgs []provider.Message) int {
	n := 0
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Type == provider.BlockOpaque {
				n++
			}
		}
	}
	return n
}

func TestWithoutReasoning(t *testing.T) {
	t.Parallel()
	history := []provider.Message{
		provider.UserText("oi"),
		{Role: provider.RoleAssistant, Blocks: []provider.Block{thought}},
		provider.UserText("e agora?"),
		{Role: provider.RoleAssistant, Blocks: []provider.Block{thought, {Type: provider.BlockText, Text: "feito"}}},
		provider.UserText("mais"),
	}
	kept, at, dropped := withoutReasoning(&fakeProvider{}, history, 2)
	if !dropped || len(kept) != 4 || countOpaque(kept) != 0 {
		t.Fatalf("dropped = %v, %d mensagens, %d blocos de raciocínio", dropped, len(kept), countOpaque(kept))
	}
	if at != 1 || kept[at].Text() != "e agora?" {
		t.Errorf("a marca deveria seguir a mensagem dela: at = %d", at)
	}
	if _, at, _ := withoutReasoning(&fakeProvider{}, history, len(history)); at != 4 {
		t.Errorf("a marca no fim deveria ficar no fim: at = %d", at)
	}
	if _, at, _ := withoutReasoning(&fakeProvider{}, history, -1); at != -1 {
		t.Errorf("sem marca, at = %d", at)
	}

	plain := kept
	again, at, dropped := withoutReasoning(&fakeProvider{}, plain, 1)
	if dropped || at != 1 || len(again) != len(plain) {
		t.Errorf("sem raciocínio, nada muda: dropped = %v, at = %d", dropped, at)
	}
	if _, _, dropped := withoutReasoning(fakeWithoutDropper{}, history, -1); dropped {
		t.Error("provedor sem DropReasoning não descarta nada")
	}
}

type fakeWithoutDropper struct{ provider.Provider }

func TestAgent_SwitchingTheModelDropsTheOldReasoning(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Settings{Model: "um", Effort: "high"}, func(int, provider.Request) (*provider.Response, error) {
		return thoughtful("feito"), nil
	})
	ctx := context.Background()
	if _, err := h.agent.Run(ctx, "oi"); err != nil {
		t.Fatal(err)
	}
	h.agent.SetModel("dois", "high", "")
	if _, err := h.agent.Run(ctx, "e agora?"); err != nil {
		t.Fatal(err)
	}
	if n := countOpaque(h.provider.request(1).Messages); n != 0 {
		t.Errorf("o pedido ao modelo novo levou %d blocos de raciocínio do antigo", n)
	}
	if len(h.provider.request(1).Messages) != 3 {
		t.Errorf("o resto da conversa deveria ficar: %+v", h.provider.request(1).Messages)
	}
	if len(h.journal.resets) != 1 || countOpaque(h.journal.resets[0]) != 0 {
		t.Fatalf("o histórico deveria ser regravado uma vez, sem o raciocínio: %d regravações", len(h.journal.resets))
	}

	// The reasoning the new model writes goes back to it.
	if _, err := h.agent.Run(ctx, "mais"); err != nil {
		t.Fatal(err)
	}
	if n := countOpaque(h.provider.request(2).Messages); n != 1 {
		t.Errorf("o raciocínio do modelo novo deveria voltar a ele; vieram %d blocos", n)
	}
	if len(h.journal.resets) != 1 {
		t.Errorf("sem outra troca, nada a regravar: %d regravações", len(h.journal.resets))
	}
}

func TestAgent_SwitchingOnlyTheEffortKeepsTheReasoning(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Settings{Model: "um", Effort: "high"}, func(int, provider.Request) (*provider.Response, error) {
		return thoughtful("feito"), nil
	})
	ctx := context.Background()
	if _, err := h.agent.Run(ctx, "oi"); err != nil {
		t.Fatal(err)
	}
	h.agent.SetModel("um", "low", "")
	// Away and back before the next request: the model that reads is the one that wrote.
	h.agent.SetModel("dois", "low", "")
	h.agent.SetModel("um", "low", "")
	if _, err := h.agent.Run(ctx, "e agora?"); err != nil {
		t.Fatal(err)
	}
	req := h.provider.request(1)
	if n := countOpaque(req.Messages); n != 1 {
		t.Errorf("o mesmo modelo lê o próprio raciocínio; vieram %d blocos", n)
	}
	if req.Effort != "low" {
		t.Errorf("esforço = %q", req.Effort)
	}
	if len(h.journal.resets) != 0 {
		t.Errorf("nada a regravar: %d regravações", len(h.journal.resets))
	}
}

// A history whose reasoning already left (the prefix changed too) is not
// rewritten again.
func TestAgent_NothingToDropRewritesNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Settings{Model: "um"}, func(int, provider.Request) (*provider.Response, error) {
		return say("ok"), nil
	})
	if err := h.agent.Restore([]provider.Message{provider.UserText("oi"), say("feito").Message}, nil); err != nil {
		t.Fatal(err)
	}
	h.agent.reasoningFrom("velho")
	if _, err := h.agent.Run(context.Background(), "e agora?"); err != nil {
		t.Fatal(err)
	}
	if len(h.journal.resets) != 0 {
		t.Errorf("sem raciocínio para tirar, nada a regravar: %d regravações", len(h.journal.resets))
	}
}

// The summary request goes to the new model too: it cannot carry the old reasoning.
func TestAgent_CompactionAfterASwitchGoesWithoutTheOldReasoning(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Settings{Model: "um", CompactTokens: 500}, func(n int, req provider.Request) (*provider.Response, error) {
		if n == 0 {
			resp := thoughtful("feito")
			resp.Usage = provider.Usage{InputTokens: 900}
			return resp, nil
		}
		return say("RESUMO"), nil
	})
	ctx := context.Background()
	if _, err := h.agent.Run(ctx, "oi"); err != nil {
		t.Fatal(err)
	}
	h.agent.SetModel("dois", "", "")
	if _, err := h.agent.Run(ctx, "e agora?"); err != nil {
		t.Fatal(err)
	}
	summary := h.provider.request(1)
	if !isSummary(summary) {
		t.Fatalf("o segundo pedido deveria ser o do resumo:\n%s", lastMessage(summary))
	}
	if n := countOpaque(summary.Messages); n != 0 || summary.Model != "dois" {
		t.Errorf("o pedido de resumo foi a %q com %d blocos de raciocínio", summary.Model, n)
	}
}

func isSummary(req provider.Request) bool {
	return lastMessage(req) == compactPrompt
}

// A message that leaves the history with the reasoning moves the mark of the
// unanswered message: taking it back still finds it.
func TestAgent_TakeBackAfterTheReasoningLeft(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	h := newHarness(t, Settings{Model: "um"}, func(int, provider.Request) (*provider.Response, error) {
		cancel()
		return nil, ctx.Err()
	})
	history := []provider.Message{
		provider.UserText("oi"),
		{Role: provider.RoleAssistant, Blocks: []provider.Block{thought}},
		provider.UserText("segue"),
		say("feito").Message,
	}
	if err := h.agent.Restore(history, nil); err != nil {
		t.Fatal(err)
	}
	h.agent.reasoningFrom("velho")
	if _, err := h.agent.Run(ctx, "arrume o login"); !errors.Is(err, context.Canceled) {
		t.Fatalf("erro = %v, quero context.Canceled", err)
	}
	if n := len(h.provider.request(0).Messages); n != 4 {
		t.Errorf("o pedido deveria ir com 4 mensagens, foi com %d", n)
	}
	ok, err := h.agent.TakeBack()
	if err != nil || !ok {
		t.Fatalf("TakeBack = %v, %v; quero a mensagem tirada", ok, err)
	}
	kept := h.agent.snapshot()
	if len(kept) != 3 || kept[2].Text() != "feito" {
		t.Errorf("só a mensagem sem resposta deveria sair: %+v", kept)
	}
}
