package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MatheusGustav/mister/internal/config"
	"github.com/MatheusGustav/mister/internal/provider"
	"github.com/MatheusGustav/mister/internal/role"
	"github.com/MatheusGustav/mister/internal/tool"
)

// newProject creates a git repository with one commit.
func newProject(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return newRepo(t, filepath.Join(base, "proj"))
}

// newRepo creates, at dir, a git repository with one commit.
func newRepo(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "LEIAME.md"), []byte("projeto de teste\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "master"},
		{"-c", "user.name=teste", "-c", "user.email=teste@exemplo.test", "add", "."},
		{"-c", "user.name=teste", "-c", "user.email=teste@exemplo.test", "commit", "-q", "-m", "início"},
	} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
}

type session struct {
	rt       *Runtime
	provider *fakeProvider
	project  string
	store    *Store
	opts     Options
}

func isThread(req provider.Request) bool {
	return strings.HasPrefix(req.System, "Você escreve código")
}

// newSession builds a runtime over a real git project. The handlers answer for
// the host and for the threads; n counts the requests of each kind.
func newSession(t *testing.T, cfg config.Config, host, threads func(n int, req provider.Request) (*provider.Response, error)) *session {
	t.Helper()
	return newSessionAt(t, newProject(t), cfg, host, threads)
}

// sessionTools returns a new registry with the tools of newSession, for a
// runtime that has to keep the same prefix.
func sessionTools(t *testing.T) *tool.Registry {
	t.Helper()
	registry := tool.NewRegistry()
	tools := append(tool.FileTools(), tool.SearchTools("", nil)...)
	tools = append(tools, tool.ShellTools(tool.DefaultShellLimits())...)
	tools = append(tools, tool.Tool{
		Name:   WebSearchTool,
		Schema: tool.Object(nil, map[string]any{}),
		Run: func(context.Context, *tool.Env, json.RawMessage) tool.Result {
			return tool.OK("busca do cliente")
		},
	})
	if err := registry.Register(tools...); err != nil {
		t.Fatal(err)
	}
	return registry
}

// newSessionAt is newSession with the session open at project, which does not
// have to be a git repository. The rules of another repository come from its
// AGENTS.md, as in the command line.
func newSessionAt(t *testing.T, project string, cfg config.Config, host, threads func(n int, req provider.Request) (*provider.Response, error)) *session {
	t.Helper()
	roles, err := role.Load()
	if err != nil {
		t.Fatal(err)
	}
	registry := sessionTools(t)
	store := OpenStore(t.TempDir(), "sessao-teste")

	var mu sync.Mutex
	hostN, threadN := 0, 0
	prov := &fakeProvider{handler: func(_ int, req provider.Request) (*provider.Response, error) {
		mu.Lock()
		var n int
		handler := host
		if isThread(req) {
			n, handler = threadN, threads
			threadN++
		} else {
			n = hostN
			hostN++
		}
		mu.Unlock()
		return handler(n, req)
	}}
	opts := Options{
		Config: cfg, Provider: prov, Registry: registry, Roles: roles, Store: store,
		SessionID: "sessao-teste", Project: project, ProjectRules: "regra do projeto: testes sempre",
		RulesOf: func(repo string) (string, error) {
			data, err := os.ReadFile(filepath.Join(repo, "AGENTS.md"))
			if errors.Is(err, os.ErrNotExist) {
				return "", nil
			}
			return string(data), err
		},
	}
	rt, err := NewRuntime(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return &session{rt: rt, provider: prov, project: project, store: store, opts: opts}
}

func testConfig() config.Config {
	cfg := config.Default()
	cfg.WebSearch = "exa"
	return cfg
}

func delegate(name, task string) *provider.Response {
	return use(toolUse{id: "d-" + name, name: "delegar", input: map[string]any{"nome": name, "tarefa": task, "modelo": "sonnet", "esforco": "medium"}})
}

func wait() *provider.Response {
	return use(toolUse{id: "w", name: "aguardar_threads", input: map[string]any{"timeout_segundos": 30}})
}

func TestRuntime_DelegateRunsThreadInItsOwnWorktree(t *testing.T) {
	t.Parallel()
	var report string
	s := newSession(t, testConfig(),
		func(n int, req provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				return delegate("ajuste", "Pedido: crie o arquivo novo.txt"), nil
			case 1:
				return wait(), nil
			default:
				report = lastMessage(req)
				return say("revisado"), nil
			}
		},
		func(n int, req provider.Request) (*provider.Response, error) {
			if n == 0 {
				return use(toolUse{id: "w1", name: "escrever_arquivo", input: map[string]any{"caminho": "novo.txt", "conteudo": "feito pelo thread"}}), nil
			}
			return say("Relatório: criei novo.txt"), nil
		})

	got, err := s.rt.Send(context.Background(), "crie o arquivo")
	if err != nil {
		t.Fatal(err)
	}
	if got != "revisado" {
		t.Errorf("resposta do host = %q", got)
	}
	if !strings.Contains(report, "Relatório: criei novo.txt") || !strings.Contains(report, "thread ajuste (terminou)") {
		t.Errorf("o relatório não voltou ao host:\n%s", report)
	}

	worktree := s.project + "-wt-ajuste"
	if data, err := os.ReadFile(filepath.Join(worktree, "novo.txt")); err != nil || string(data) != "feito pelo thread" {
		t.Errorf("o arquivo deveria estar na worktree do thread: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(s.project, "novo.txt")); !os.IsNotExist(err) {
		t.Errorf("o arquivo não deveria aparecer na pasta principal: %v", err)
	}
	if branch, err := git(context.Background(), worktree, "rev-parse", "--abbrev-ref", "HEAD"); err != nil || branch != "wt/ajuste" {
		t.Errorf("branch da worktree = %q, %v; quero wt/ajuste", branch, err)
	}

	var hostReq, threadReq provider.Request
	for i := range s.provider.count() {
		req := s.provider.request(i)
		if isThread(req) && threadReq.System == "" {
			threadReq = req
		} else if !isThread(req) && hostReq.System == "" {
			hostReq = req
		}
	}
	for _, spec := range threadReq.Tools {
		if spec.Name == "delegar" || spec.Name == "aguardar_threads" || spec.Name == "continuar_thread" {
			t.Errorf("o thread recebeu a ferramenta %s", spec.Name)
		}
	}
	hasDelegate := false
	for _, spec := range hostReq.Tools {
		hasDelegate = hasDelegate || spec.Name == "delegar"
	}
	if !hasDelegate {
		t.Error("o host deveria ter a ferramenta delegar")
	}
	task := threadReq.Messages[0].Text()
	for _, want := range []string{"Pasta: " + worktree, "branch wt/ajuste", "Pedido: crie o arquivo novo.txt"} {
		if !strings.Contains(task, want) {
			t.Errorf("a tarefa do thread não contém %q:\n%s", want, task)
		}
	}
	if threadReq.Model != "claude-sonnet-5-5" || threadReq.Effort != "medium" {
		t.Errorf("modelo e esforço escolhidos pelo host não chegaram: %q %q", threadReq.Model, threadReq.Effort)
	}
	for _, req := range []provider.Request{hostReq, threadReq} {
		if !strings.Contains(req.System, "regra do projeto: testes sempre") {
			t.Error("as regras do projeto deveriam estar nas instruções dos dois agentes")
		}
	}
	if !strings.Contains(hostReq.Messages[0].Text(), "Projeto: "+s.project) {
		t.Errorf("a primeira mensagem do host deveria dizer o projeto:\n%s", hostReq.Messages[0].Text())
	}
}

func TestRuntime_ThreadIsConfinedToItsWorktree(t *testing.T) {
	t.Parallel()
	var results []string
	var s *session
	s = newSession(t, testConfig(),
		func(n int, req provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				return delegate("preso", "tente sair"), nil
			case 1:
				return wait(), nil
			default:
				return say("ok"), nil
			}
		},
		func(n int, req provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				return use(
					toolUse{id: "a", name: "escrever_arquivo", input: map[string]any{"caminho": filepath.Join(s.project, "invadido.txt"), "conteudo": "x"}},
					toolUse{id: "b", name: "editar_arquivo", input: map[string]any{"caminho": "../proj/LEIAME.md", "antigo": "projeto", "novo": "x"}},
					toolUse{id: "c", name: "ler_arquivo", input: map[string]any{"caminho": filepath.Join(s.project, "LEIAME.md")}},
					toolUse{id: "d", name: "delegar", input: map[string]any{"nome": "neto", "tarefa": "x"}},
				), nil
			default:
				for _, b := range req.Messages[len(req.Messages)-1].Blocks {
					results = append(results, fmt.Sprintf("%v:%s", b.IsError, b.Text))
				}
				return say("não consegui sair"), nil
			}
		})

	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	if len(results) != 4 {
		t.Fatalf("quero 4 resultados, veio %d: %v", len(results), results)
	}
	for i, want := range []string{"só mexe dentro", "só mexe dentro", "só mexe dentro", "não tem a ferramenta"} {
		if !strings.HasPrefix(results[i], "true:") || !strings.Contains(results[i], want) {
			t.Errorf("chamada %d deveria ser recusada com %q: %s", i, want, results[i])
		}
	}
	if _, err := os.Stat(filepath.Join(s.project, "invadido.txt")); !os.IsNotExist(err) {
		t.Error("o thread gravou na pasta principal")
	}
	if data, _ := os.ReadFile(filepath.Join(s.project, "LEIAME.md")); string(data) != "projeto de teste\n" {
		t.Errorf("o thread alterou a pasta principal: %q", data)
	}
}

func TestRuntime_HostReadsThreadWorktreeButDoesNotWriteThere(t *testing.T) {
	t.Parallel()
	var results []string
	var s *session
	s = newSession(t, testConfig(),
		func(n int, req provider.Request) (*provider.Response, error) {
			wt := s.project + "-wt-revisao"
			switch n {
			case 0:
				return delegate("revisao", "crie a.txt"), nil
			case 1:
				return wait(), nil
			case 2:
				return use(
					toolUse{id: "r", name: "ler_arquivo", input: map[string]any{"caminho": filepath.Join(wt, "a.txt")}},
					toolUse{id: "w", name: "escrever_arquivo", input: map[string]any{"caminho": filepath.Join(wt, "a.txt"), "conteudo": "do host"}},
				), nil
			default:
				for _, b := range req.Messages[len(req.Messages)-1].Blocks {
					results = append(results, fmt.Sprintf("%v:%s", b.IsError, b.Text))
				}
				return say("ok"), nil
			}
		},
		func(n int, _ provider.Request) (*provider.Response, error) {
			if n == 0 {
				return use(toolUse{id: "w1", name: "escrever_arquivo", input: map[string]any{"caminho": "a.txt", "conteudo": "do thread"}}), nil
			}
			return say("feito"), nil
		})

	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || !strings.HasPrefix(results[0], "false:") || !strings.Contains(results[0], "do thread") {
		t.Errorf("o host deveria conseguir ler a worktree do thread: %v", results)
	}
	if len(results) == 2 && !strings.HasPrefix(results[1], "true:") {
		t.Errorf("o host não deveria gravar na worktree do thread: %s", results[1])
	}
}

func TestRuntime_DelegateValidation(t *testing.T) {
	t.Parallel()
	cfg := testConfig()
	cfg.MaxThreads = 1
	release := make(chan struct{})
	var results []string
	s := newSession(t, cfg,
		func(n int, req provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				return delegate("primeiro", "fique rodando"), nil
			case 1:
				return use(
					toolUse{id: "1", name: "delegar", input: map[string]any{"nome": "segundo", "tarefa": "x"}},
					toolUse{id: "2", name: "delegar", input: map[string]any{"nome": "primeiro", "tarefa": "x"}},
					toolUse{id: "3", name: "delegar", input: map[string]any{"nome": "Nome Ruim", "tarefa": "x"}},
					toolUse{id: "4", name: "delegar", input: map[string]any{"nome": "vazio", "tarefa": " "}},
					toolUse{id: "5", name: "delegar", input: map[string]any{"nome": "outro", "tarefa": "x", "agente": "inexistente"}},
					toolUse{id: "6", name: "delegar", input: map[string]any{"nome": "esforco", "tarefa": "x", "esforco": "turbo"}},
					toolUse{id: "7", name: "continuar_thread", input: map[string]any{"nome": "primeiro", "mensagem": "oi"}},
					toolUse{id: "8", name: "continuar_thread", input: map[string]any{"nome": "ninguem", "mensagem": "oi"}},
				), nil
			default:
				for _, b := range req.Messages[len(req.Messages)-1].Blocks {
					results = append(results, b.Text)
				}
				close(release)
				return say("ok"), nil
			}
		},
		func(int, provider.Request) (*provider.Response, error) {
			<-release
			return say("liberado"), nil
		})

	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	wants := []string{"na fila (esperando vaga: 1 de 1", "já existe um thread", "inválido", "veio vazia", "não existe", "esforço \"turbo\" inválido", "ainda está rodando", "não existe thread"}
	if len(results) != len(wants) {
		t.Fatalf("quero %d resultados, veio %d: %v", len(wants), len(results), results)
	}
	for i, want := range wants {
		if !strings.Contains(results[i], want) {
			t.Errorf("chamada %d: quero %q em %q", i+1, want, results[i])
		}
	}
	if _, err := os.Stat(s.project + "-wt-vazio"); !os.IsNotExist(err) {
		t.Error("uma delegação recusada não deveria deixar worktree")
	}
}

func TestRuntime_ContinueThreadKeepsItsConversation(t *testing.T) {
	t.Parallel()
	var secondRound provider.Request
	s := newSession(t, testConfig(),
		func(n int, req provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				return delegate("ajuste", "faça a primeira parte"), nil
			case 1:
				return wait(), nil
			case 2:
				return use(toolUse{id: "c", name: "continuar_thread", input: map[string]any{"nome": "ajuste", "mensagem": "faltou o teste"}}), nil
			case 3:
				return wait(), nil
			default:
				return say(lastMessage(req)), nil
			}
		},
		func(n int, req provider.Request) (*provider.Response, error) {
			if n == 0 {
				return say("primeiro relatório"), nil
			}
			secondRound = req
			return say("segundo relatório"), nil
		})

	got, err := s.rt.Send(context.Background(), "vai")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "segundo relatório") || strings.Contains(got, "primeiro relatório") {
		t.Errorf("a segunda espera deveria trazer só o relatório novo:\n%s", got)
	}
	if len(secondRound.Messages) != 3 || secondRound.Messages[2].Text() != "faltou o teste" {
		t.Errorf("o thread deveria continuar a mesma conversa: %d mensagens", len(secondRound.Messages))
	}
}

func TestRuntime_ThreadsOfTheSameRoleShareThePrefix(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(n int, _ provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				return use(
					toolUse{id: "1", name: "delegar", input: map[string]any{"nome": "um", "tarefa": "tarefa um"}},
					toolUse{id: "2", name: "delegar", input: map[string]any{"nome": "dois", "tarefa": "tarefa dois"}},
				), nil
			case 1, 2:
				return wait(), nil
			default:
				return say("ok"), nil
			}
		},
		func(int, provider.Request) (*provider.Response, error) { return say("feito"), nil })

	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	var threads []provider.Request
	for i := range s.provider.count() {
		if req := s.provider.request(i); isThread(req) {
			threads = append(threads, req)
		}
	}
	if len(threads) != 2 {
		t.Fatalf("quero 2 pedidos de thread, veio %d", len(threads))
	}
	a, b := threads[0], threads[1]
	if a.System != b.System || a.Model != b.Model || a.Effort != b.Effort {
		t.Error("threads do mesmo agente deveriam ter as mesmas instruções, modelo e esforço")
	}
	aTools, _ := json.Marshal(a.Tools)
	bTools, _ := json.Marshal(b.Tools)
	if string(aTools) != string(bTools) {
		t.Error("threads do mesmo agente deveriam ter as mesmas definições de ferramenta, na mesma ordem")
	}
	if strings.Contains(a.System, "tarefa um") || strings.Contains(a.System, "-wt-") {
		t.Error("o que é de cada thread (tarefa, pasta) não pode estar nas instruções fixas")
	}
	if a.Messages[0].Text() == b.Messages[0].Text() {
		t.Error("cada thread deveria receber a própria tarefa na primeira mensagem")
	}
}

func TestRuntime_HostIsToldAboutThreadFinishedMeanwhile(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(n int, req provider.Request) (*provider.Response, error) {
			if n == 0 {
				return delegate("solto", "rápido"), nil
			}
			return say("ok"), nil
		},
		func(int, provider.Request) (*provider.Response, error) { return say("acabei"), nil })

	if _, err := s.rt.Send(context.Background(), "delegue e volte"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		s.rt.mu.Lock()
		status := s.rt.threads["solto"].meta.Status
		s.rt.mu.Unlock()
		if status == StatusDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("o thread não terminou")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := s.rt.Send(context.Background(), "e agora?"); err != nil {
		t.Fatal(err)
	}
	var hostReqs []provider.Request
	for i := range s.provider.count() {
		if req := s.provider.request(i); !isThread(req) {
			hostReqs = append(hostReqs, req)
		}
	}
	// The thread may finish before or after the host's first turn ends: either
	// way the host hears about it once, in the next message it receives.
	notices := 0
	for _, msg := range hostReqs[len(hostReqs)-1].Messages {
		for _, b := range msg.Blocks {
			if strings.Contains(b.Text, "[aviso] o thread solto terminou") {
				notices++
			}
		}
	}
	if notices != 1 {
		t.Errorf("o host deveria ser avisado uma vez do thread que terminou, foi %d", notices)
	}
	if !strings.Contains(s.rt.Report(), "relatório ainda não lido") {
		t.Errorf("o relatório de agentes deveria marcar o que falta ler:\n%s", s.rt.Report())
	}
}

func TestRuntime_ResumeRestoresHostAndThreads(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	s := newSession(t, testConfig(),
		func(n int, req provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				return use(
					toolUse{id: "1", name: "delegar", input: map[string]any{"nome": "pronto", "tarefa": "termine"}},
					toolUse{id: "2", name: "delegar", input: map[string]any{"nome": "preso", "tarefa": "espere"}},
				), nil
			case 1:
				return wait(), nil
			default:
				return say("um terminou"), nil
			}
		},
		func(_ int, req provider.Request) (*provider.Response, error) {
			if strings.Contains(req.Messages[0].Text(), "espere") {
				<-release
				return nil, context.Canceled
			}
			return say("relatório pronto"), nil
		})
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	// What the session file says while the thread still runs is what a crash leaves behind.
	crashed, err := s.store.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}
	close(release)

	registry := tool.NewRegistry()
	if err := registry.Register(tool.FileTools()...); err != nil {
		t.Fatal(err)
	}
	var resumedReq provider.Request
	opts := s.opts
	opts.Registry = registry
	opts.Provider = &fakeProvider{handler: func(_ int, req provider.Request) (*provider.Response, error) {
		resumedReq = req
		return say("continuei"), nil
	}}
	rt, err := NewRuntime(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.Resume(crashed); err != nil {
		t.Fatal(err)
	}

	rt.mu.Lock()
	preso, pronto := rt.threads["preso"].meta, rt.threads["pronto"].meta
	rt.mu.Unlock()
	if preso.Status != StatusInterrupted || preso.Reported {
		t.Errorf("o thread que rodava deveria voltar como interrompido e por ler: %+v", preso)
	}
	if pronto.Status != StatusDone || !pronto.Reported {
		t.Errorf("o thread terminado e lido deveria voltar igual: %+v", pronto)
	}
	if _, err := rt.Send(context.Background(), "onde paramos?"); err != nil {
		t.Fatal(err)
	}
	if n := len(resumedReq.Messages); n != 7 {
		t.Errorf("o host retomado deveria mandar as 6 mensagens salvas mais a pergunta nova, mandou %d", n)
	}
	if strings.Contains(resumedReq.Messages[len(resumedReq.Messages)-1].Text(), "Projeto: ") {
		t.Error("a apresentação do projeto só vai na primeira mensagem da sessão")
	}
}

// The provider refuses reasoning written under another system prompt: a
// session resumed after the rules changed goes on without the old reasoning.
func TestRuntime_ResumeDropsReasoningWhenThePrefixChanged(t *testing.T) {
	t.Parallel()
	thought := provider.Block{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"thinking"}`)}
	answer := func(text string) *provider.Response {
		resp := say(text)
		resp.Message.Blocks = append([]provider.Block{thought}, resp.Message.Blocks...)
		return resp
	}
	reasoning := func(msgs []provider.Message) int {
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
	resume := func(t *testing.T, s *session, rules string) (provider.Request, []string) {
		t.Helper()
		saved, err := s.store.LoadMeta()
		if err != nil {
			t.Fatal(err)
		}
		var req provider.Request
		var notices []string
		opts := s.opts
		opts.Registry = tool.NewRegistry()
		if err := opts.Registry.Register(tool.FileTools()...); err != nil {
			t.Fatal(err)
		}
		opts.ProjectRules = rules
		opts.Hooks.OnNotice = func(_, text string) { notices = append(notices, text) }
		opts.Provider = &fakeProvider{handler: func(_ int, r provider.Request) (*provider.Response, error) {
			req = r
			return answer("continuei"), nil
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

	s := newSession(t, testConfig(),
		func(int, provider.Request) (*provider.Response, error) { return answer("feito"), nil }, nil)
	// The first resume changes the tools, the second keeps everything and the
	// third changes the rules.
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	req, notices := resume(t, s, s.opts.ProjectRules)
	if n := reasoning(req.Messages); n != 0 {
		t.Errorf("com as ferramentas mudadas, o raciocínio antigo deveria sair; ficaram %d blocos", n)
	}
	if len(req.Messages) != 3 || req.Messages[1].Text() != "feito" {
		t.Errorf("o resto da conversa deveria ficar: %+v", req.Messages)
	}
	if len(notices) != 1 || !strings.Contains(notices[0], "raciocínio antigo") {
		t.Errorf("avisos = %q, quero o aviso do raciocínio", notices)
	}

	req, notices = resume(t, s, s.opts.ProjectRules)
	if n := reasoning(req.Messages); n != 1 {
		t.Errorf("sem mudança, o raciocínio da sessão retomada deveria voltar; vieram %d blocos", n)
	}
	if len(notices) != 0 {
		t.Errorf("sem mudança não há aviso: %q", notices)
	}

	req, _ = resume(t, s, "regra nova do projeto")
	if n := reasoning(req.Messages); n != 0 {
		t.Errorf("com as regras mudadas, o raciocínio antigo deveria sair; ficaram %d blocos", n)
	}
	if !strings.Contains(req.System, "regra nova do projeto") {
		t.Error("a sessão retomada deveria seguir as regras de hoje")
	}
	history, err := s.store.Load(HostID)
	if err != nil {
		t.Fatal(err)
	}
	if n := reasoning(history); n != 1 {
		t.Errorf("no disco só deveria ficar o raciocínio escrito depois da mudança; ficaram %d blocos", n)
	}
}

func TestRuntime_ResumeKeepsTheMeasures(t *testing.T) {
	t.Parallel()
	usage := provider.Usage{InputTokens: 100, OutputTokens: 20, CacheReadTokens: 300, CacheWriteTokens: 50}
	measured := func(resp *provider.Response) *provider.Response {
		resp.Usage = usage
		return resp
	}
	s := newSession(t, testConfig(),
		func(n int, _ provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				return measured(delegate("medido", "faça")), nil
			case 1:
				return measured(wait()), nil
			default:
				return measured(say("pronto")), nil
			}
		},
		func(int, provider.Request) (*provider.Response, error) { return measured(say("relatório")), nil })
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	before, beforeThread := s.rt.Host().Stats(), s.rt.threads["medido"].agent.Stats()
	if before.Requests != 3 || before.ToolCalls != 2 || beforeThread.Requests != 1 {
		t.Fatalf("medidas antes de retomar: host %+v, thread %+v", before, beforeThread)
	}
	saved, err := s.store.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}

	rt, err := NewRuntime(context.Background(), func() Options {
		opts := s.opts
		opts.Registry = tool.NewRegistry()
		if err := opts.Registry.Register(tool.FileTools()...); err != nil {
			t.Fatal(err)
		}
		opts.Provider = &fakeProvider{handler: func(int, provider.Request) (*provider.Response, error) {
			return measured(say("continuei")), nil
		}}
		return opts
	}())
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.Resume(saved); err != nil {
		t.Fatal(err)
	}
	if got := rt.Host().Stats(); got != before {
		t.Errorf("o host retomado deveria voltar com as medidas gravadas:\n%+v\nquero\n%+v", got, before)
	}
	if got := rt.threads["medido"].agent.Stats(); got != beforeThread {
		t.Errorf("o thread retomado deveria voltar com as medidas gravadas:\n%+v\nquero\n%+v", got, beforeThread)
	}
	if _, err := rt.Send(context.Background(), "e agora?"); err != nil {
		t.Fatal(err)
	}
	after := rt.Host().Stats()
	if after.Requests != 4 || after.InputTokens != 400 || after.CacheReadTokens != 1200 {
		t.Errorf("a contagem deveria seguir de onde parou: %+v", after)
	}
}

func TestRuntime_CloseStopsRunningThreads(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	s := newSession(t, testConfig(),
		func(n int, _ provider.Request) (*provider.Response, error) {
			if n == 0 {
				return delegate("longo", "rode para sempre"), nil
			}
			return say("ok"), nil
		},
		func(n int, _ provider.Request) (*provider.Response, error) {
			if n == 0 {
				close(started)
			}
			return use(toolUse{id: "s", name: "rodar_comando", input: map[string]any{"comando": "sleep 60"}}), nil
		})
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	<-started
	done := make(chan error, 1)
	go func() { done <- s.rt.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Close não parou o thread")
	}
	meta, err := s.store.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}
	if len(meta.Threads) != 1 || meta.Threads[0].Status != StatusInterrupted {
		t.Errorf("o thread parado deveria ficar gravado como interrompido: %+v", meta.Threads)
	}
}

func TestRuntime_WebSearch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		mode       string
		native     bool
		wantNative bool
	}{
		{name: "provedor com pesquisa própria usa a nativa", mode: "auto", native: true, wantNative: true},
		{name: "provedor sem pesquisa própria usa a Exa", mode: "auto", native: false, wantNative: false},
		{name: "configurado para a Exa", mode: "exa", native: true, wantNative: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := config.Default()
			cfg.WebSearch = tt.mode
			cfg.WebSearchMaxUses = 3
			s := newSession(t, cfg,
				func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil },
				func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil })
			s.provider.native = tt.native
			// The capability is read when the agent is built: build the host again.
			host, err := s.rt.newAgent(s.rt.hostMeta, s.opts.Roles[role.Host], "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := host.Run(context.Background(), "pesquise"); err != nil {
				t.Fatal(err)
			}
			req := s.provider.request(0)
			clientTool := false
			for _, spec := range req.Tools {
				clientTool = clientTool || spec.Name == WebSearchTool
			}
			if tt.wantNative {
				if req.WebSearch == nil || req.WebSearch.MaxUses != 3 {
					t.Errorf("quero a pesquisa nativa com limite 3: %+v", req.WebSearch)
				}
				if clientTool {
					t.Error("com a pesquisa nativa, a ferramenta do cliente não deveria ir junto")
				}
			} else {
				if req.WebSearch != nil {
					t.Error("não deveria pedir a pesquisa nativa")
				}
				if !clientTool {
					t.Error("a ferramenta de pesquisa do cliente deveria estar disponível")
				}
			}
		})
	}
}

func TestRuntime_DelegateNeedsGit(t *testing.T) {
	t.Parallel()
	var result string
	s := newSession(t, testConfig(),
		func(n int, req provider.Request) (*provider.Response, error) {
			if n == 0 {
				return delegate("semgit", "x"), nil
			}
			result = lastMessage(req)
			return say("ok"), nil
		},
		func(int, provider.Request) (*provider.Response, error) { return say("x"), nil })
	if err := os.RemoveAll(filepath.Join(s.project, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result, "repositório git") {
		t.Errorf("sem git, delegar deveria explicar o motivo: %s", result)
	}
}

// delegateTo is delegate with the repository the thread works on.
func delegateTo(name, repo, task string) *provider.Response {
	return use(toolUse{id: "d-" + name, name: "delegar", input: map[string]any{"nome": name, "tarefa": task, "repositorio": repo}})
}

// homeSession opens a session in a folder that is not a git repository, with
// the repository proj inside it, and returns both.
func homeSession(t *testing.T, host, threads func(n int, req provider.Request) (*provider.Response, error)) (*session, string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "casa")
	repo := newRepo(t, filepath.Join(home, "proj"))
	if err := os.Mkdir(filepath.Join(repo, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("regra do repositório proj"), 0o644); err != nil {
		t.Fatal(err)
	}
	return newSessionAt(t, home, testConfig(), host, threads), repo
}

// resumed builds a new runtime over the saved session, as opening it again does.
func resumed(t *testing.T, s *session) *Runtime {
	t.Helper()
	saved, err := s.store.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}
	opts := s.opts
	opts.Registry = tool.NewRegistry()
	if err := opts.Registry.Register(tool.FileTools()...); err != nil {
		t.Fatal(err)
	}
	opts.Provider = &fakeProvider{handler: func(int, provider.Request) (*provider.Response, error) { return say("continuei"), nil }}
	rt, err := NewRuntime(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	if err := rt.Resume(saved); err != nil {
		t.Fatal(err)
	}
	return rt
}

func TestRuntime_DelegateToARepositoryInsideTheSession(t *testing.T) {
	t.Parallel()
	var launched string
	s, repo := homeSession(t,
		func(n int, req provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				// A folder inside the repository stands for the repository.
				return delegateTo("fora", "proj/docs", "Pedido: ajuste o LEIAME"), nil
			case 1:
				launched = lastMessage(req)
				return wait(), nil
			default:
				return say("revisado"), nil
			}
		},
		func(int, provider.Request) (*provider.Response, error) { return say("Relatório: feito"), nil })
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}

	worktree := repo + "-wt-fora"
	if filepath.Dir(worktree) != s.project {
		t.Fatalf("a worktree deveria ficar ao lado do repositório, dentro da sessão: %s", worktree)
	}
	if branch, err := git(context.Background(), worktree, "rev-parse", "--abbrev-ref", "HEAD"); err != nil || branch != "wt/fora" {
		t.Errorf("branch da worktree = %q, %v; quero wt/fora", branch, err)
	}
	if !strings.Contains(launched, "em "+worktree) || !strings.Contains(launched, "a partir do repositório "+repo) {
		t.Errorf("a resposta do delegar deveria dizer a worktree e o repositório:\n%s", launched)
	}
	saved, err := s.store.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Threads) != 1 || saved.Threads[0].Repo != repo || saved.Threads[0].Root != worktree {
		t.Errorf("a sessão deveria gravar o repositório do thread: %+v", saved.Threads)
	}

	var hostReq, threadReq provider.Request
	for i := range s.provider.count() {
		req := s.provider.request(i)
		if isThread(req) && threadReq.System == "" {
			threadReq = req
		} else if !isThread(req) && hostReq.System == "" {
			hostReq = req
		}
	}
	task := threadReq.Messages[0].Text()
	for _, want := range []string{"Pasta: " + worktree + " (branch wt/fora)", "Projeto principal: " + repo + " (não mexa nele)", "Pedido: ajuste o LEIAME"} {
		if !strings.Contains(task, want) {
			t.Errorf("a tarefa do thread não contém %q:\n%s", want, task)
		}
	}
	if !strings.Contains(threadReq.System, "regra do repositório proj") || strings.Contains(threadReq.System, "regra do projeto: testes sempre") {
		t.Error("o thread deveria seguir as regras do repositório onde trabalha, não as da pasta da sessão")
	}
	if !strings.Contains(hostReq.System, "regra do projeto: testes sempre") {
		t.Error("o host continua com as regras da pasta da sessão")
	}
}

func TestRuntime_DelegateRepositoryValidation(t *testing.T) {
	t.Parallel()
	var results []string
	var s *session
	var outside string
	s, _ = homeSession(t,
		func(n int, req provider.Request) (*provider.Response, error) {
			if n == 0 {
				return use(
					toolUse{id: "1", name: "delegar", input: map[string]any{"nome": "absoluto", "tarefa": "x", "repositorio": outside}},
					toolUse{id: "2", name: "delegar", input: map[string]any{"nome": "atalho", "tarefa": "x", "repositorio": "atalho"}},
					toolUse{id: "3", name: "delegar", input: map[string]any{"nome": "subir", "tarefa": "x", "repositorio": "../fora"}},
					toolUse{id: "4", name: "delegar", input: map[string]any{"nome": "solta", "tarefa": "x", "repositorio": "solta"}},
					toolUse{id: "5", name: "delegar", input: map[string]any{"nome": "vazio", "tarefa": "x", "repositorio": "vazio"}},
					toolUse{id: "6", name: "delegar", input: map[string]any{"nome": "nada", "tarefa": "x", "repositorio": "nada"}},
					toolUse{id: "7", name: "delegar", input: map[string]any{"nome": "sessao", "tarefa": "x"}},
				), nil
			}
			for _, b := range req.Messages[len(req.Messages)-1].Blocks {
				results = append(results, b.Text)
			}
			return say("ok"), nil
		},
		func(int, provider.Request) (*provider.Response, error) { return say("x"), nil })
	outside = newRepo(t, filepath.Join(filepath.Dir(s.project), "fora"))
	if err := os.Symlink(outside, filepath.Join(s.project, "atalho")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(s.project, "solta"), 0o755); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(s.project, "vazio")
	if out, err := exec.Command("git", "init", "-q", empty).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	wants := [][]string{
		{"fora da pasta da sessão"},
		{"fora da pasta da sessão"},
		{"fora da pasta da sessão"},
		{"não é um repositório git", filepath.Join(s.project, "solta")},
		{"pelo menos um commit", empty},
		{"não é uma pasta que existe"},
		{"repositório git", "passe o caminho dele em 'repositorio'"},
	}
	if len(results) != len(wants) {
		t.Fatalf("quero %d resultados, veio %d: %v", len(wants), len(results), results)
	}
	for i, want := range wants {
		for _, w := range want {
			if !strings.Contains(results[i], w) {
				t.Errorf("chamada %d: quero %q em %q", i+1, w, results[i])
			}
		}
	}
	for _, dir := range []string{s.project, filepath.Dir(s.project)} {
		if found, _ := filepath.Glob(filepath.Join(dir, "*-wt-*")); len(found) > 0 {
			t.Errorf("uma delegação recusada não deveria deixar worktree: %v", found)
		}
	}
	if saved, err := s.store.LoadMeta(); err == nil && len(saved.Threads) > 0 {
		t.Errorf("nenhum thread deveria ter sido criado: %+v", saved.Threads)
	}
}

// Naming the session's own repository is the same as not naming one: nothing
// is recorded, and the session reads as it did before 'repositorio' existed.
func TestRuntime_DelegateToTheSessionRepositoryRecordsNothing(t *testing.T) {
	t.Parallel()
	var s *session
	s = newSession(t, testConfig(),
		func(n int, req provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				return use(
					toolUse{id: "1", name: "delegar", input: map[string]any{"nome": "ponto", "tarefa": "x", "repositorio": "."}},
					toolUse{id: "2", name: "delegar", input: map[string]any{"nome": "absoluto", "tarefa": "x", "repositorio": s.project}},
					toolUse{id: "3", name: "delegar", input: map[string]any{"nome": "sem", "tarefa": "x"}},
				), nil
			case 1:
				return wait(), nil
			default:
				return say("ok"), nil
			}
		},
		func(int, provider.Request) (*provider.Response, error) { return say("feito"), nil })
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	saved, err := s.store.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Threads) != 3 {
		t.Fatalf("quero 3 threads, veio %+v", saved.Threads)
	}
	for _, tm := range saved.Threads {
		if tm.Repo != "" || tm.Root != worktreePath(s.project, tm.ID) {
			t.Errorf("thread %s: repositório %q, pasta %q; quero vazio e %s", tm.ID, tm.Repo, tm.Root, worktreePath(s.project, tm.ID))
		}
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"repositorio"`) {
		t.Errorf("sem repositório próprio, o campo não vai para o arquivo da sessão: %s", raw)
	}
}

// A session saved before 'repositorio' existed has no such field: its threads
// come back on the session's folder.
func TestRuntime_ResumeThreadSavedWithoutRepository(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(n int, _ provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				return delegate("antigo", "Pedido: x"), nil
			case 1:
				return wait(), nil
			default:
				return say("ok"), nil
			}
		},
		func(int, provider.Request) (*provider.Response, error) { return say("feito"), nil })
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	rt := resumed(t, s)
	a := rt.threads["antigo"].agent
	if a == nil {
		t.Fatal("o thread deveria voltar com o agente")
	}
	worktree := worktreePath(s.project, "antigo")
	if !strings.Contains(a.set.Preamble, "Projeto principal: "+s.project+" (não mexa nele)") || !strings.Contains(a.set.Preamble, "Pasta: "+worktree) {
		t.Errorf("o preâmbulo do thread retomado deveria apontar a pasta da sessão:\n%s", a.set.Preamble)
	}
	if !strings.Contains(a.set.System, "regra do projeto: testes sempre") {
		t.Error("o thread retomado segue as regras da pasta da sessão")
	}
	if _, err := rt.host.env.Workspace.Resolve(filepath.Join(worktree, "LEIAME.md"), false); err != nil {
		t.Errorf("o host retomado deveria ler a worktree: %v", err)
	}
}

func TestRuntime_ResumeThreadOnAnotherRepository(t *testing.T) {
	t.Parallel()
	s, repo := homeSession(t,
		func(n int, _ provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				return delegateTo("fora", "proj", "Pedido: x"), nil
			case 1:
				return wait(), nil
			default:
				return say("ok"), nil
			}
		},
		func(int, provider.Request) (*provider.Response, error) { return say("feito"), nil })
	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("regra nova do repositório proj"), 0o644); err != nil {
		t.Fatal(err)
	}
	rt := resumed(t, s)
	a := rt.threads["fora"].agent
	if a == nil {
		t.Fatal("o thread deveria voltar com o agente")
	}
	worktree := repo + "-wt-fora"
	if !strings.Contains(a.set.Preamble, "Projeto principal: "+repo+" (não mexa nele)") || !strings.Contains(a.set.Preamble, "Pasta: "+worktree) {
		t.Errorf("o preâmbulo do thread retomado deveria apontar o repositório dele:\n%s", a.set.Preamble)
	}
	if !strings.Contains(a.set.System, "regra nova do repositório proj") {
		t.Error("o thread retomado deveria seguir as regras de hoje do repositório onde trabalha")
	}
	if _, err := rt.host.env.Workspace.Resolve(filepath.Join(worktree, "LEIAME.md"), false); err != nil {
		t.Errorf("o host retomado deveria ler a worktree: %v", err)
	}

	// Rules that cannot be read leave the thread without an agent, like a
	// removed worktree: the session still opens.
	s.opts.RulesOf = func(string) (string, error) { return "", errors.New("sem permissão") }
	if rt := resumed(t, s); rt.threads["fora"].agent != nil {
		t.Error("sem as regras do repositório, o thread não deveria voltar com agente")
	}
}

func ask(question string) *provider.Response {
	return use(toolUse{id: "p", name: AskHostTool, input: map[string]any{"pergunta": question}})
}

func answer(name, text string) *provider.Response {
	return use(toolUse{id: "r-" + name, name: "continuar_thread", input: map[string]any{"nome": name, "mensagem": text}})
}

func threadStatus(s *session, name string) string {
	s.rt.mu.Lock()
	defer s.rt.mu.Unlock()
	return s.rt.threads[name].meta.Status
}

// A thread stops in the middle of its task with a question, the host receives
// it, answers, and the thread carries on in the same round with the answer.
func TestRuntime_ThreadAsksTheHostAndCarriesOn(t *testing.T) {
	t.Parallel()
	var question, afterAnswer string
	var s *session
	s = newSession(t, testConfig(),
		func(n int, req provider.Request) (*provider.Response, error) {
			switch n {
			case 0:
				return delegate("cobranca", "ajuste a cobrança"), nil
			case 1:
				return wait(), nil
			case 2:
				question = lastMessage(req)
				if got := threadStatus(s, "cobranca"); got != StatusWaiting {
					t.Errorf("com a pergunta feita o thread deveria estar %q, está %q", StatusWaiting, got)
				}
				if report := s.rt.Report(); !strings.Contains(report, "esperando resposta") || !strings.Contains(report, "Pergunta: cobra no cancelamento?") {
					t.Errorf("listar_threads deveria mostrar o thread parado e a pergunta:\n%s", report)
				}
				return answer("cobranca", "não cobra"), nil
			case 3:
				return wait(), nil
			default:
				return say(lastMessage(req)), nil
			}
		},
		func(n int, req provider.Request) (*provider.Response, error) {
			if n == 0 {
				return ask("  cobra no cancelamento?  "), nil
			}
			afterAnswer = lastMessage(req)
			return say("relatório: fiz sem cobrar"), nil
		})

	got, err := s.rt.Send(context.Background(), "vai")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"thread cobranca parou com uma pergunta", "cobra no cancelamento?", "Responda com continuar_thread"} {
		if !strings.Contains(question, want) {
			t.Errorf("a pergunta deveria chegar ao host por aguardar_threads com %q:\n%s", want, question)
		}
	}
	if afterAnswer != "Resposta do host:\nnão cobra" {
		t.Errorf("o thread deveria receber a resposta como resultado da ferramenta: %q", afterAnswer)
	}
	if !strings.Contains(got, "relatório: fiz sem cobrar") || !strings.Contains(got, "(terminou)") {
		t.Errorf("depois da resposta o thread deveria terminar a mesma rodada:\n%s", got)
	}
	meta, err := s.store.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}
	if th := meta.Threads[0]; th.Status != StatusDone || th.Question != "" || th.Asked {
		t.Errorf("a pergunta respondida não deveria ficar gravada: %+v", th)
	}
}

func TestRuntime_WaitingThread(t *testing.T) {
	t.Parallel()
	cfg := testConfig()
	cfg.MaxThreads = 1
	var results []string
	var s *session
	s = newSession(t, cfg,
		func(n int, req provider.Request) (*provider.Response, error) {
			results = append(results, lastMessage(req))
			switch n {
			case 0:
				return delegate("duvida", "tarefa com dúvida"), nil
			case 1:
				return wait(), nil
			case 2:
				// The question was read: waiting again does not block nor repeat it.
				return wait(), nil
			case 3:
				return delegate("outro", "outra tarefa"), nil
			case 4:
				return use(toolUse{id: "h", name: AskHostTool, input: map[string]any{"pergunta": "posso?"}}), nil
			default:
				return say("fim do turno"), nil
			}
		},
		func(int, provider.Request) (*provider.Response, error) { return ask("qual o prazo?"), nil })

	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	if len(results) < 6 {
		t.Fatalf("o host fez %d pedidos, quero 6", len(results))
	}
	if !strings.Contains(results[2], "qual o prazo?") {
		t.Errorf("a primeira espera deveria trazer a pergunta:\n%s", results[2])
	}
	if strings.Contains(results[3], "qual o prazo?") || !strings.Contains(results[3], "Parado esperando a sua resposta (continuar_thread): duvida") {
		t.Errorf("a segunda espera deveria voltar na hora, sem repetir a pergunta e lembrando quem espera:\n%s", results[3])
	}
	if !strings.Contains(results[4], "na fila (esperando vaga: 1 de 1") {
		t.Errorf("o thread que espera resposta guarda o seu lugar no limite, e o novo espera na fila:\n%s", results[4])
	}
	if !strings.Contains(results[5], `o agente "host" não tem a ferramenta "perguntar_host"`) {
		t.Errorf("o host não pergunta a si mesmo:\n%s", results[5])
	}
	// A custom host role that lists the tool is refused by the tool itself.
	asked, _ := s.rt.opts.Registry.Get(AskHostTool)
	if res := asked.Run(context.Background(), &tool.Env{AgentID: HostID}, json.RawMessage(`{"pergunta":"posso?"}`)); !res.IsError || !strings.Contains(res.Content, "é para um thread perguntar a você") {
		t.Errorf("a ferramenta deveria recusar o host: %+v", res)
	}

	// The host ended its turn without answering: the next message reminds
	// nothing, because the question was already read.
	meta, err := s.store.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}
	if th := meta.Threads[0]; th.Status != StatusWaiting || th.Question != "qual o prazo?" || !th.Asked {
		t.Errorf("o thread parado deveria ficar gravado com a pergunta: %+v", th)
	}

	// A session closed with the question pending tells the host what it was.
	if err := s.rt.Close(); err != nil {
		t.Fatal(err)
	}
	closed, err := s.store.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}
	if th := closed.Threads[0]; th.Status != StatusInterrupted || !strings.Contains(th.Report, "esperava a resposta desta pergunta: qual o prazo?") || th.Question != "" {
		t.Errorf("fechar com a pergunta pendente deveria guardar a pergunta no relatório: %+v", th)
	}

	// A crash leaves the waiting status on disk: resuming turns it into a
	// report with the question.
	opts := s.opts
	opts.Registry = tool.NewRegistry()
	if err := opts.Registry.Register(tool.FileTools()...); err != nil {
		t.Fatal(err)
	}
	opts.Provider = &fakeProvider{handler: func(int, provider.Request) (*provider.Response, error) { return say("ok"), nil }}
	rt, err := NewRuntime(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.Resume(meta); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	resumed := rt.threads["duvida"].meta
	rt.mu.Unlock()
	if resumed.Status != StatusInterrupted || resumed.Reported || resumed.Question != "" ||
		!strings.Contains(resumed.Report, "esperava a resposta desta pergunta: qual o prazo?") {
		t.Errorf("o thread que esperava deveria voltar interrompido, com a pergunta no relatório: %+v", resumed)
	}
	// The one left in line does not start on its own, and keeps its task.
	rt.mu.Lock()
	inLine := rt.threads["outro"].meta
	queued := len(rt.queue)
	rt.mu.Unlock()
	if inLine.Status != StatusInterrupted || inLine.Pending != "outra tarefa" || !strings.Contains(inLine.Report, "na fila") || queued != 0 {
		t.Errorf("o thread na fila deveria voltar parado, com a tarefa guardada: %+v (fila %d)", inLine, queued)
	}
}

func TestRuntime_HostIsToldAboutAQuestionAskedMeanwhile(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(),
		func(n int, req provider.Request) (*provider.Response, error) {
			if n == 0 {
				return delegate("solto", "tarefa"), nil
			}
			return say("ok"), nil
		},
		func(int, provider.Request) (*provider.Response, error) { return ask("pode apagar?"), nil })

	if _, err := s.rt.Send(context.Background(), "delegue e volte"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for threadStatus(s, "solto") != StatusWaiting {
		if time.Now().After(deadline) {
			t.Fatal("o thread não chegou a perguntar")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for range 2 {
		if _, err := s.rt.Send(context.Background(), "e agora?"); err != nil {
			t.Fatal(err)
		}
	}
	notices := 0
	for i := range s.provider.count() {
		req := s.provider.request(i)
		if isThread(req) {
			continue
		}
		last := req.Messages[len(req.Messages)-1]
		for _, b := range last.Blocks {
			if strings.Contains(b.Text, "[aviso] o thread solto parou com uma pergunta") {
				notices++
			}
		}
	}
	if notices != 1 {
		t.Errorf("o host deveria ser avisado uma vez da pergunta, foi %d", notices)
	}
}

func TestRuntime_TakeBackOfTheFirstMessageSendsThePreambleAgain(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	s := newSession(t, testConfig(),
		func(n int, _ provider.Request) (*provider.Response, error) {
			if n == 0 {
				cancel()
				return nil, ctx.Err()
			}
			return say("ok"), nil
		}, nil)

	if _, err := s.rt.Send(ctx, "primeira"); !errors.Is(err, context.Canceled) {
		t.Fatalf("erro = %v, quero context.Canceled", err)
	}
	if ok, err := s.rt.TakeBack(); !ok || err != nil {
		t.Fatalf("TakeBack = %v, %v", ok, err)
	}
	if _, err := s.rt.Send(context.Background(), "de novo"); err != nil {
		t.Fatal(err)
	}
	sent := s.provider.request(1).Messages
	if len(sent) != 1 || !strings.Contains(sent[0].Text(), s.rt.host.set.Preamble) || !strings.Contains(sent[0].Text(), "de novo") {
		t.Errorf("a mensagem seguinte deveria ir sozinha e com o preâmbulo: %+v", sent)
	}
	if strings.Contains(sent[0].Text(), "primeira") {
		t.Error("a mensagem tirada não pode ir ao modelo")
	}
}
