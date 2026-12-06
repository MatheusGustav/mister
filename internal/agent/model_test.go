package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/MatheusGustav/mister/internal/provider"
	"github.com/MatheusGustav/mister/internal/tool"
)

// countIn counts the blocks of the request's messages that contain text.
func countIn(req provider.Request, text string) int {
	n := 0
	for _, msg := range req.Messages {
		for _, b := range msg.Blocks {
			if strings.Contains(b.Text, text) {
				n++
			}
		}
	}
	return n
}

// hostRequests returns the requests the host made, in order.
func hostRequests(s *session) []provider.Request {
	var out []provider.Request
	for i := range s.provider.count() {
		if req := s.provider.request(i); !isThread(req) {
			out = append(out, req)
		}
	}
	return out
}

func TestRuntime_SwitchHostModel(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil },
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil })
	ctx := context.Background()
	if _, err := s.rt.Send(ctx, "oi"); err != nil {
		t.Fatal(err)
	}
	first := s.provider.request(0)
	if first.Model != "claude-opus-5-5" || first.Effort != "high" {
		t.Fatalf("o host deveria começar no modelo e no esforço do papel, foi %q/%q", first.Model, first.Effort)
	}

	effort, err := s.rt.SwitchHostModel(provider.ModelInfo{ID: "claude-novo", Effort: true, Efforts: []string{"low", "high"}})
	if err != nil {
		t.Fatal(err)
	}
	if effort != "high" {
		t.Errorf("o esforço aceito pelo modelo novo deveria ficar, ficou %q", effort)
	}
	if m, e := s.rt.HostModel(); m != "claude-novo" || e != "high" {
		t.Errorf("HostModel = %q/%q", m, e)
	}
	// The preamble survives a compaction word for word: it has to name the new model.
	if p := s.rt.host.preamble(); !strings.Contains(p, "Modelo: claude-novo\n") {
		t.Errorf("o preâmbulo do host deveria citar o modelo novo:\n%s", p)
	}
	if _, err := s.rt.Send(ctx, "e agora?"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rt.Send(ctx, "de novo"); err != nil {
		t.Fatal(err)
	}
	reqs := hostRequests(s)
	if got := reqs[1]; got.Model != "claude-novo" || got.Effort != "high" {
		t.Errorf("o pedido depois da troca deveria ir com o modelo novo, foi %q/%q", got.Model, got.Effort)
	}
	notice := "[aviso] o usuário trocou o seu modelo para claude-novo (esforço high)."
	if !strings.Contains(lastMessage(reqs[1]), notice) {
		t.Errorf("a mensagem depois da troca deveria trazer o aviso:\n%s", lastMessage(reqs[1]))
	}
	if n := countIn(reqs[2], "trocou o seu modelo"); n != 1 {
		t.Errorf("o host deveria ver o aviso uma vez só, viu %d", n)
	}
	if strings.Contains(lastMessage(reqs[2]), "trocou o seu modelo") {
		t.Error("o aviso não deveria se repetir na mensagem seguinte")
	}

	if err := s.rt.SetHostEffort("low"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rt.Send(ctx, "mais leve"); err != nil {
		t.Fatal(err)
	}
	reqs = hostRequests(s)
	last := reqs[len(reqs)-1]
	if last.Model != "claude-novo" || last.Effort != "low" {
		t.Errorf("o pedido depois de trocar o esforço foi %q/%q", last.Model, last.Effort)
	}
	if !strings.Contains(lastMessage(last), "trocou o seu modelo para claude-novo (esforço low).") {
		t.Errorf("a troca de esforço também deveria avisar o host:\n%s", lastMessage(last))
	}

	saved, err := s.store.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Host.Model != "claude-novo" || saved.Host.Effort != "low" {
		t.Errorf("a sessão deveria gravar o modelo escolhido, gravou %q/%q", saved.Host.Model, saved.Host.Effort)
	}
}

func TestRuntime_SwitchingToTheSameModelTellsNothing(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil },
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil })
	if _, err := s.rt.SwitchHostModel(provider.ModelInfo{ID: "claude-opus-5-5", Effort: true, Efforts: []string{"high"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rt.Send(context.Background(), "oi"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(lastMessage(s.provider.request(0)), "trocou o seu modelo") {
		t.Error("escolher o modelo que já está em uso não deveria avisar o host")
	}
}

func TestRuntime_SwitchHostModelFixesTheEffort(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil },
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil })

	// high (the host role's level) is not accepted: no level at all.
	effort, err := s.rt.SwitchHostModel(provider.ModelInfo{ID: "claude-medio", Effort: true, Efforts: []string{"low", "medium"}})
	if err != nil {
		t.Fatal(err)
	}
	if effort != "" {
		t.Errorf("sem aceitar o esforço atual nem o do papel, o esforço deveria ficar vazio, ficou %q", effort)
	}
	if err := s.rt.SetHostEffort("low"); err != nil {
		t.Fatal(err)
	}
	// low is not accepted, but the role's high is.
	effort, err = s.rt.SwitchHostModel(provider.ModelInfo{ID: "claude-forte", Effort: true, Efforts: []string{"high", "max"}})
	if err != nil {
		t.Fatal(err)
	}
	if effort != "high" {
		t.Errorf("o esforço deveria voltar ao do papel do host, ficou %q", effort)
	}
	// A model without effort levels takes none.
	effort, err = s.rt.SwitchHostModel(provider.ModelInfo{ID: "claude-simples"})
	if err != nil {
		t.Fatal(err)
	}
	if effort != "" {
		t.Errorf("modelo sem esforço deveria ficar sem esforço, ficou %q", effort)
	}

	if _, err := s.rt.Send(context.Background(), "oi"); err != nil {
		t.Fatal(err)
	}
	req := s.provider.request(0)
	if req.Model != "claude-simples" || req.Effort != "" {
		t.Errorf("o pedido foi %q/%q", req.Model, req.Effort)
	}
	if n := countIn(req, "trocou o seu modelo"); n != 1 {
		t.Errorf("trocas ainda não lidas deveriam virar um aviso só, o mais novo; foram %d", n)
	}
	if !strings.Contains(lastMessage(req), "claude-simples (esforço padrão do modelo).") {
		t.Errorf("o aviso deveria trazer a última troca:\n%s", lastMessage(req))
	}
}

// The switch takes effect from the next request, even in the middle of a turn.
func TestRuntime_SwitchHostModelDuringATurn(t *testing.T) {
	t.Parallel()
	switched := make(chan struct{})
	var s *session
	s = newSession(t, testConfig(),
		func(n int, req provider.Request) (*provider.Response, error) {
			if n == 0 {
				go func() {
					defer close(switched)
					if _, err := s.rt.SwitchHostModel(provider.ModelInfo{ID: "claude-novo", Effort: true, Efforts: []string{"medium", "high"}}); err != nil {
						t.Error(err)
					}
					if err := s.rt.SetHostEffort("medium"); err != nil {
						t.Error(err)
					}
				}()
				<-switched
				return use(toolUse{id: "1", name: "listar_pasta", input: map[string]any{"caminho": "."}}), nil
			}
			return say("pronto"), nil
		},
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil })

	// Someone else reads the model while the turn runs, as the screen does.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				s.rt.HostModel()
				s.rt.host.Model()
			}
		}
	}()
	_, err := s.rt.Send(context.Background(), "liste")
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	reqs := hostRequests(s)
	if len(reqs) != 2 {
		t.Fatalf("o host deveria fazer 2 pedidos, fez %d", len(reqs))
	}
	if reqs[0].Model != "claude-opus-5-5" {
		t.Errorf("o primeiro pedido foi antes da troca, mas foi com %q", reqs[0].Model)
	}
	if reqs[1].Model != "claude-novo" || reqs[1].Effort != "medium" {
		t.Errorf("o pedido seguinte do mesmo turno deveria ir com o modelo novo, foi %q/%q", reqs[1].Model, reqs[1].Effort)
	}
}

func TestRuntime_ResumeKeepsTheChosenModel(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil },
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil })
	if _, err := s.rt.Send(context.Background(), "oi"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rt.SwitchHostModel(provider.ModelInfo{ID: "claude-novo", Effort: true, Efforts: []string{"low", "high"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.rt.SetHostEffort("low"); err != nil {
		t.Fatal(err)
	}

	rt := resumed(t, s)
	if m, e := rt.HostModel(); m != "claude-novo" || e != "low" {
		t.Errorf("a sessão retomada deveria voltar com o modelo escolhido, voltou com %q/%q", m, e)
	}
	if _, err := rt.Send(context.Background(), "voltei"); err != nil {
		t.Fatal(err)
	}
	req := rt.opts.Provider.(*fakeProvider).request(0)
	if req.Model != "claude-novo" || req.Effort != "low" {
		t.Errorf("o pedido da sessão retomada foi %q/%q", req.Model, req.Effort)
	}
	if strings.Contains(lastMessage(req), "trocou o seu modelo") {
		t.Error("a retomada não é uma troca: o host não deveria ser avisado")
	}

	// A --modelo given when opening is newer than the saved choice.
	saved, err := s.store.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}
	opts := s.opts
	opts.HostModel = "sonnet"
	opts.Registry = tool.NewRegistry()
	if err := opts.Registry.Register(tool.FileTools()...); err != nil {
		t.Fatal(err)
	}
	opts.Provider = &fakeProvider{handler: func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil }}
	flagged, err := NewRuntime(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = flagged.Close() })
	if err := flagged.Resume(saved); err != nil {
		t.Fatal(err)
	}
	if m, e := flagged.HostModel(); m != "claude-sonnet-5-5" || e != "high" {
		t.Errorf("com --modelo, a retomada deveria usar o modelo pedido e o esforço do papel, usou %q/%q", m, e)
	}
	if m, _ := flagged.host.Model(); m != "claude-sonnet-5-5" {
		t.Errorf("o agente do host ficou com %q", m)
	}
}

// The provider refuses reasoning another model wrote: after a switch of
// model, the host's next request goes without it, and so does the disk.
func TestRuntime_SwitchHostModelDropsTheReasoning(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(int, provider.Request) (*provider.Response, error) { return thoughtful("feito"), nil }, nil)
	ctx := context.Background()
	if _, err := s.rt.Send(ctx, "oi"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rt.SwitchHostModel(provider.ModelInfo{ID: "claude-novo", Effort: true, Efforts: []string{"high"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rt.Send(ctx, "e agora?"); err != nil {
		t.Fatal(err)
	}
	req := s.provider.request(1)
	if n := countOpaque(req.Messages); n != 0 {
		t.Errorf("o pedido ao modelo novo levou %d blocos de raciocínio do antigo", n)
	}
	if n := countIn(req, "trocou o seu modelo"); n != 1 {
		t.Errorf("o host deveria ser avisado uma vez da troca, foi %d", n)
	}
	saved, err := s.store.Load(HostID)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 4 || countOpaque(saved[:3]) != 0 || countOpaque(saved[3:]) != 1 {
		t.Errorf("no disco só deveria ficar o raciocínio do modelo novo: %+v", saved)
	}
}

func TestRuntime_SetHostEffortKeepsTheReasoning(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(int, provider.Request) (*provider.Response, error) { return thoughtful("feito"), nil }, nil)
	ctx := context.Background()
	if _, err := s.rt.Send(ctx, "oi"); err != nil {
		t.Fatal(err)
	}
	if err := s.rt.SetHostEffort("low"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rt.Send(ctx, "e agora?"); err != nil {
		t.Fatal(err)
	}
	if n := countOpaque(s.provider.request(1).Messages); n != 1 {
		t.Errorf("trocando só o esforço, o raciocínio deveria ficar; vieram %d blocos", n)
	}
}

// resumeAs opens the saved session again, as with --modelo hostModel ("" for
// none). With sameTools the prefix stays; without, the tools change.
func resumeAs(t *testing.T, s *session, hostModel string, sameTools bool) (req provider.Request, notices []string) {
	t.Helper()
	saved, err := s.store.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}
	opts := s.opts
	opts.HostModel = hostModel
	opts.Registry = sessionTools(t)
	if !sameTools {
		opts.Registry = tool.NewRegistry()
		if err := opts.Registry.Register(tool.FileTools()...); err != nil {
			t.Fatal(err)
		}
	}
	opts.Hooks.OnNotice = func(_, text string) { notices = append(notices, text) }
	opts.Provider = &fakeProvider{handler: func(_ int, r provider.Request) (*provider.Response, error) {
		req = r
		return thoughtful("continuei"), nil
	}}
	rt, err := NewRuntime(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.Resume(saved); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Send(context.Background(), "onde paramos?"); err != nil {
		t.Fatal(err)
	}
	return req, notices
}

func TestRuntime_ResumeWithAnotherModelDropsTheReasoning(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(int, provider.Request) (*provider.Response, error) { return thoughtful("feito"), nil }, nil)
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}

	// The same model, asked for again: the reasoning stays.
	req, notices := resumeAs(t, s, "opus", true)
	if req.Model != "claude-opus-5-5" {
		t.Fatalf("modelo = %q", req.Model)
	}
	if n := countOpaque(req.Messages); n != 1 {
		t.Errorf("com o mesmo modelo, o raciocínio deveria voltar; vieram %d blocos", n)
	}
	if countIn(req, "trocou o seu modelo") != 0 || len(notices) != 0 {
		t.Errorf("sem troca, nada a avisar: %q", notices)
	}

	// Another model: the reasoning leaves and the host hears of the switch.
	req, notices = resumeAs(t, s, "sonnet", true)
	if req.Model != "claude-sonnet-5-5" {
		t.Fatalf("modelo = %q", req.Model)
	}
	if n := countOpaque(req.Messages); n != 0 {
		t.Errorf("com outro modelo, o raciocínio antigo deveria sair; ficaram %d blocos", n)
	}
	if len(req.Messages) != 5 {
		t.Errorf("o resto da conversa deveria ficar: %d mensagens", len(req.Messages))
	}
	if n := countIn(req, "trocou o seu modelo para claude-sonnet-5-5 (esforço high)."); n != 1 {
		t.Errorf("o host deveria saber do modelo novo uma vez, soube %d:\n%s", n, lastMessage(req))
	}
	if len(notices) != 0 {
		t.Errorf("a troca não fala de instruções nem de ferramentas: %q", notices)
	}
	saved, err := s.store.Load(HostID)
	if err != nil {
		t.Fatal(err)
	}
	if n := countOpaque(saved); n != 1 || countOpaque(saved[len(saved)-1:]) != 1 {
		t.Errorf("no disco só deveria ficar o raciocínio do modelo novo; ficaram %d blocos", n)
	}
}

// The prefix and the model changed together: the reasoning leaves once, with
// one notice.
func TestRuntime_ResumeWithAnotherModelAndOtherTools(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(int, provider.Request) (*provider.Response, error) { return thoughtful("feito"), nil }, nil)
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	req, notices := resumeAs(t, s, "sonnet", false)
	if n := countOpaque(req.Messages); n != 0 {
		t.Errorf("o raciocínio antigo deveria sair; ficaram %d blocos", n)
	}
	if len(notices) != 1 {
		t.Errorf("um aviso só, o das ferramentas: %q", notices)
	}
	if n := countIn(req, "trocou o seu modelo"); n != 1 {
		t.Errorf("o host deveria saber do modelo novo uma vez, soube %d", n)
	}
}

func TestRuntime_ModelsWithoutAListingProvider(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil },
		func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil })
	if _, err := s.rt.Models(context.Background()); !errors.Is(err, ErrNoModelList) {
		t.Errorf("provedor sem listagem deveria devolver ErrNoModelList, devolveu %v", err)
	}
}
