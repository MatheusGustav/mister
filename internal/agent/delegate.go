package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/MatheusGustav/mister/internal/role"
	"github.com/MatheusGustav/mister/internal/tool"
)

const (
	waitDefault = 10 * time.Minute
	waitMax     = 30 * time.Minute
)

// AskHostTool is the tool a thread stops its task with to ask the host.
const AskHostTool = "perguntar_host"

// delegationTools are the tools the host follows its threads with, the one a
// thread asks the host with and the one the host asks the user with.
func (rt *Runtime) delegationTools() []tool.Tool {
	return []tool.Tool{rt.delegateTool(), rt.waitTool(), rt.continueTool(), rt.listTool(), rt.askTool(), rt.askUserTool()}
}

func (rt *Runtime) askTool() tool.Tool {
	type input struct {
		Pergunta string `json:"pergunta"`
	}
	return tool.Tool{
		Name: AskHostTool,
		Description: "Para a tarefa e pergunta ao host, que responde ele mesmo ou leva a pergunta ao usuário. Você fica parado até a resposta chegar e continua de onde estava. " +
			"Use só para dúvida de regra de negócio (regra, plano, preço, o que o cliente final vê e paga) de que o resto da tarefa depende. " +
			"Não use para escolha técnica: essa você decide e escreve no relatório. Se o resto da tarefa não depende da resposta, siga e ponha a pergunta no topo do relatório. " +
			"Uma pergunta por chamada, curta, de sim ou não quando der, com o que o host precisa saber para responder sem reler o código.",
		Schema: tool.Object([]string{"pergunta"}, map[string]any{
			"pergunta": tool.Str("a pergunta, com o contexto e as opções que você vê"),
		}),
		Run: func(ctx context.Context, env *tool.Env, raw json.RawMessage) tool.Result {
			if env.AgentID == HostID {
				return tool.Fail("%s é para um thread perguntar a você. A sua pergunta vai direto ao usuário, na resposta.", AskHostTool)
			}
			in, err := tool.Decode[input](raw)
			if err != nil {
				return tool.Fail("%v", err)
			}
			question := strings.TrimSpace(in.Pergunta)
			if question == "" {
				return tool.Fail("'pergunta' veio vazia.")
			}
			ans, err := rt.ask(ctx, env.AgentID, question)
			if err != nil {
				return tool.Fail("a pergunta ficou sem resposta: %v", err)
			}
			if ans.user {
				return tool.OK("Resposta do usuário, escrita direto para você, sem passar pelo host:\n%s", ans.text)
			}
			return tool.OK("Resposta do host:\n%s", ans.text)
		},
	}
}

// onlyHost refuses the delegation tools to any agent that is not the host,
// whatever its role file says.
func onlyHost(env *tool.Env) (tool.Result, bool) {
	if env.AgentID != HostID {
		return tool.Fail("só o host da sessão delega e acompanha threads; um thread não cria outro."), false
	}
	return tool.Result{}, true
}

func (rt *Runtime) delegateTool() tool.Tool {
	type input struct {
		Nome    string `json:"nome"`
		Tarefa  string `json:"tarefa"`
		Modelo  string `json:"modelo"`
		Esforco string `json:"esforco"`
		Agente  string `json:"agente"`
		Repo    string `json:"repositorio"`
	}
	return tool.Tool{
		Name: "delegar",
		Description: "Cria um thread: um agente novo, numa git worktree própria (pasta irmã do repositório, branch wt/<nome>, saindo do commit atual dele), " +
			"com uma tarefa bem definida. O repositório é a pasta da sessão, ou o que vier em 'repositorio', que precisa estar dentro dela. Devolve na hora; o thread trabalha sozinho e o relatório chega por aguardar_threads. " +
			"Se não houver vaga ou memória agora, o thread espera na fila e começa sozinho: não delegue de novo. " +
			"A 'tarefa' é o único contexto que o thread recebe: escreva o pedido, o que já foi conferido no código e as decisões já tomadas.",
		Schema: tool.Object([]string{"nome", "tarefa"}, map[string]any{
			"nome":    tool.Str("nome curto do pedido, em minúsculas com hífens (vira o nome da worktree e da branch)"),
			"tarefa":  tool.Str("o recado completo para o thread"),
			"modelo":  tool.Str("modelo do thread: sonnet, opus ou fable (opcional, padrão: o do agente)"),
			"esforco": tool.Str("esforço do thread: low, medium, high, xhigh ou max (opcional, padrão: o do agente)"),
			"agente":  tool.Str("qual agente roda a tarefa (opcional, padrão: thread)"),
			"repositorio": tool.Str("caminho do repositório git onde o thread trabalha, absoluto ou relativo à pasta da sessão, e dentro dela " +
				"(opcional, padrão: a pasta da sessão). Use quando a sessão está aberta fora do repositório"),
		}),
		Run: func(ctx context.Context, env *tool.Env, raw json.RawMessage) tool.Result {
			if res, ok := onlyHost(env); !ok {
				return res
			}
			in, err := tool.Decode[input](raw)
			if err != nil {
				return tool.Fail("%v", err)
			}
			if !threadNameRe.MatchString(in.Nome) || in.Nome == HostID {
				return tool.Fail("nome %q inválido: use minúsculas, números e hífens (ex.: ajuste-login), e não use %q.", in.Nome, HostID)
			}
			if strings.TrimSpace(in.Tarefa) == "" {
				return tool.Fail("'tarefa' veio vazia. O thread só sabe o que estiver escrito nela.")
			}
			if in.Agente == "" {
				in.Agente = role.Thread
			}
			r, ok := rt.opts.Roles[in.Agente]
			if !ok {
				return tool.Fail("o agente %q não existe. Agentes: %s", in.Agente, strings.Join(roleNames(rt.opts.Roles), ", "))
			}
			if !role.ValidEffort(in.Esforco) {
				return tool.Fail("esforço %q inválido. Use low, medium, high, xhigh ou max.", in.Esforco)
			}
			if in.Modelo == "" {
				in.Modelo = r.Model
			}
			if in.Esforco == "" {
				in.Esforco = r.Effort
			}

			var exists bool
			rt.locked(func() { _, exists = rt.threads[in.Nome] })
			if exists {
				return tool.Fail("já existe um thread %q nesta sessão. Para mandar uma correção a ele, use continuar_thread; para outro assunto, escolha outro nome.", in.Nome)
			}
			// Checked before the worktree, so a full line leaves nothing behind.
			if full, size := rt.queueFull(); full {
				return tool.Fail("a fila já tem %d threads esperando, que é o máximo (o dobro de max_threads). Use aguardar_threads e delegue quando a fila andar.", size)
			}

			target, err := targetRepo(ctx, env.Workspace, in.Repo)
			if err != nil {
				return tool.Fail("%v", err)
			}
			meta := AgentMeta{ID: in.Nome, Role: r.Name, Model: rt.opts.Config.Model(in.Modelo), Effort: in.Esforco,
				Repo: target, Task: strings.TrimSpace(in.Tarefa), Status: StatusQueued}
			repo := rt.repoOf(meta)
			path := worktreePath(repo, in.Nome)
			branch := "wt/" + in.Nome
			meta.Root, meta.Branch = path, branch
			if _, err := os.Stat(path); err == nil {
				return tool.Fail("a pasta %s já existe. Escolha outro nome ou remova a worktree antiga (git worktree remove).", path)
			}
			if _, err := git(ctx, repo, "rev-parse", "--verify", "HEAD"); err != nil {
				hint := ""
				if target == "" {
					hint = " Se o repositório é outra pasta, dentro da pasta da sessão, passe o caminho dele em 'repositorio'."
				}
				return tool.Fail("delegar precisa que %s seja um repositório git com pelo menos um commit, para criar a worktree: %v.%s", repo, err, hint)
			}
			if _, err := git(ctx, repo, "worktree", "add", "-q", "-b", branch, path, "HEAD"); err != nil {
				return tool.Fail("não foi possível criar a worktree: %v", err)
			}

			a, err := rt.newAgent(meta, r, threadPreamble(meta, repo, rt.opts.Now()), nil)
			if err != nil {
				return tool.Fail("a worktree foi criada em %s, mas o thread não subiu: %v", path, err)
			}
			meta.Prefix = a.prefix()
			t := &thread{agent: a, meta: meta}
			rt.locked(func() {
				rt.threads[in.Nome] = t
				rt.order = append(rt.order, in.Nome)
			})
			// The host reviews the diff of the worktree, so it may read it.
			env.Workspace.AllowRead(path)

			if err := rt.enqueue(ctx, t, meta.Task); err != nil {
				// Left stopped with its task kept: continuar_thread puts it in line.
				rt.locked(func() {
					t.meta.Status, t.meta.Pending = StatusInterrupted, meta.Task
					t.meta.Report, t.meta.Reported = "não entrou na fila: "+err.Error(), true
				})
				return tool.Fail("a worktree foi criada em %s, mas o thread não entrou na fila: %v. Ele fica parado com a tarefa guardada: use continuar_thread quando a fila andar.", path, err)
			}
			rt.pump()
			status, reason := rt.threadState(in.Nome)
			if err := rt.saveMeta(); err != nil {
				return tool.Fail("o thread %s está %s, mas a sessão não foi gravada: %v", in.Nome, status, err)
			}
			from := ""
			if target != "" {
				from = ", a partir do repositório " + target
			}
			launched := fmt.Sprintf("thread %s criado (agente %s, modelo %s, esforço %s) em %s, branch %s%s.",
				in.Nome, r.Name, meta.Model, orDash(meta.Effort), path, branch, from)
			if status == StatusQueued {
				return tool.OK("%s Está na fila (%s) e começa sozinho quando houver vaga e memória. O relatório chega por aguardar_threads.", launched, reason)
			}
			return tool.OK("%s Já está rodando. Use aguardar_threads para receber o relatório.", launched)
		},
	}
}

func (rt *Runtime) waitTool() tool.Tool {
	type input struct {
		Timeout int `json:"timeout_segundos"`
	}
	return tool.Tool{
		Name: waitThreadsTool,
		Description: "Espera até algum thread terminar ou parar com uma pergunta, e devolve o relatório de cada thread terminado e a pergunta de cada thread parado que ainda não foram lidos. " +
			"Thread parado com pergunta só volta a trabalhar quando você responde com continuar_thread. " +
			"Se o tempo acabar antes, diz quem ainda está rodando: chame de novo para continuar esperando.",
		Schema: tool.Object(nil, map[string]any{
			"timeout_segundos": tool.Int(fmt.Sprintf("quanto esperar, em segundos (opcional, padrão %d, máximo %d)",
				int(waitDefault.Seconds()), int(waitMax.Seconds()))),
		}),
		Run: func(ctx context.Context, env *tool.Env, raw json.RawMessage) tool.Result {
			if res, ok := onlyHost(env); !ok {
				return res
			}
			in, err := tool.Decode[input](raw)
			if err != nil {
				return tool.Fail("%v", err)
			}
			if in.Timeout < 0 {
				return tool.Fail("'timeout_segundos' não pode ser negativo.")
			}
			wait := waitDefault
			if in.Timeout > 0 {
				wait = min(time.Duration(in.Timeout)*time.Second, waitMax)
			}
			timer := time.NewTimer(wait)
			defer timer.Stop()

			for {
				reports, running, waiting := rt.collect()
				pending := ""
				if len(waiting) > 0 {
					pending = "\n\nParado esperando a sua resposta (continuar_thread): " + strings.Join(waiting, ", ")
				}
				if len(reports) > 0 {
					if err := rt.saveMeta(); err != nil {
						return tool.Fail("%s\n[a sessão não foi gravada: %v]", strings.Join(reports, "\n\n"), err)
					}
					out := strings.Join(reports, "\n\n")
					if len(running) > 0 {
						out += "\n\nAinda rodando: " + strings.Join(running, ", ")
					}
					return tool.OK("%s%s", out, pending)
				}
				if len(running) == 0 {
					return tool.OK("nenhum thread rodando e nenhum relatório por ler.%s", pending)
				}
				select {
				case <-rt.events:
				case <-timer.C:
					return tool.OK("passaram %s e nenhum thread terminou. Ainda rodando: %s. Chame aguardar_threads de novo para continuar esperando.%s",
						wait, strings.Join(running, ", "), pending)
				case <-ctx.Done():
					return tool.Fail("a espera foi cancelada. Ainda rodando: %s.%s", strings.Join(running, ", "), pending)
				}
			}
		},
	}
}

// collect hands over the reports and the questions not yet delivered, and the
// names of the threads still running and of the ones waiting for an answer.
func (rt *Runtime) collect() (reports, running, waiting []string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, id := range rt.order {
		t := rt.threads[id]
		switch {
		case t.meta.Status == StatusRunning:
			running = append(running, id)
		case t.meta.Status == StatusQueued:
			running = append(running, id+" (na fila)")
		case t.meta.Status == StatusWaiting:
			waiting = append(waiting, id)
			if !t.meta.Asked {
				t.meta.Asked = true
				reports = append(reports, fmt.Sprintf("=== thread %s parou com uma pergunta — pasta %s, branch %s ===\n%s\n\n"+
					"Ele está parado no meio da tarefa. Responda com continuar_thread: o que for técnico você decide; regra de negócio você pergunta ao usuário antes.",
					id, t.meta.Root, t.meta.Branch, t.meta.Question))
			}
		case !t.meta.Reported:
			t.meta.Reported = true
			reports = append(reports, fmt.Sprintf("=== thread %s (%s) — pasta %s, branch %s ===\n%s",
				id, t.meta.Status, t.meta.Root, t.meta.Branch, t.meta.Report))
		}
	}
	return reports, running, waiting
}

func (rt *Runtime) continueTool() tool.Tool {
	type input struct {
		Nome     string `json:"nome"`
		Mensagem string `json:"mensagem"`
	}
	return tool.Tool{
		Name: "continuar_thread",
		Description: "Manda uma mensagem a um thread que já terminou a rodada (uma correção da revisão, uma decisão que faltava), " +
			"ou responde a pergunta de um thread que parou no meio da tarefa. " +
			"Ele continua na mesma worktree, com a conversa que já tinha. Devolve na hora; o relatório novo chega por aguardar_threads.",
		Schema: tool.Object([]string{"nome", "mensagem"}, map[string]any{
			"nome":     tool.Str("nome do thread"),
			"mensagem": tool.Str("o que ele precisa fazer ou saber agora"),
		}),
		Run: func(ctx context.Context, env *tool.Env, raw json.RawMessage) tool.Result {
			if res, ok := onlyHost(env); !ok {
				return res
			}
			in, err := tool.Decode[input](raw)
			if err != nil {
				return tool.Fail("%v", err)
			}
			if strings.TrimSpace(in.Mensagem) == "" {
				return tool.Fail("'mensagem' veio vazia.")
			}
			var (
				t      *thread
				ok     bool
				status string
				names  []string
			)
			rt.locked(func() {
				if t, ok = rt.threads[in.Nome]; ok {
					status = t.meta.Status
				}
				names = append([]string(nil), rt.order...)
			})
			switch {
			case !ok:
				return tool.Fail("não existe thread %q nesta sessão. Threads: %s", in.Nome, strings.Join(names, ", "))
			case status == StatusWaiting:
				if !rt.reply(in.Nome, threadAnswer{text: in.Mensagem}) {
					return tool.Fail("o thread %s deixou de esperar a resposta. Veja o estado dele com listar_threads.", in.Nome)
				}
				if err := rt.saveMeta(); err != nil {
					return tool.Fail("o thread %s recebeu a resposta e voltou a trabalhar, mas a sessão não foi gravada: %v", in.Nome, err)
				}
				return tool.OK("resposta entregue; o thread %s voltou a trabalhar de onde parou. Use aguardar_threads para receber o relatório.", in.Nome)
			case status == StatusRunning:
				return tool.Fail("o thread %s ainda está rodando. Espere ele terminar com aguardar_threads.", in.Nome)
			case status == StatusQueued:
				return tool.Fail("o thread %s já está na fila e começa sozinho. Espere o relatório com aguardar_threads.", in.Nome)
			case t.agent == nil:
				return tool.Fail("a worktree do thread %s não existe mais; ele não pode continuar. Delegue de novo com outro nome.", in.Nome)
			}
			status, reason, err := rt.wakeUp(ctx, t, in.Mensagem)
			if err != nil {
				return tool.Fail("o thread %s não voltou: %v. Use aguardar_threads e tente quando a fila andar.", in.Nome, err)
			}
			if err := rt.saveMeta(); err != nil {
				return tool.Fail("o thread %s está %s, mas a sessão não foi gravada: %v", in.Nome, status, err)
			}
			if status == StatusQueued {
				return tool.OK("mensagem entregue; o thread %s está na fila (%s) e volta sozinho quando houver vaga e memória. O relatório chega por aguardar_threads.", in.Nome, reason)
			}
			return tool.OK("mensagem entregue; o thread %s voltou a rodar. Use aguardar_threads para receber o relatório.", in.Nome)
		},
	}
}

func (rt *Runtime) listTool() tool.Tool {
	type input struct{}
	return tool.Tool{
		Name:        "listar_threads",
		Description: "Mostra o host e cada thread: estado, modelo, pasta, memória usada por agente, tokens, e a fila dos comandos pesados.",
		Schema:      tool.Object(nil, map[string]any{}),
		Parallel:    true,
		Run: func(_ context.Context, env *tool.Env, raw json.RawMessage) tool.Result {
			if res, ok := onlyHost(env); !ok {
				return res
			}
			if _, err := tool.Decode[input](raw); err != nil {
				return tool.Fail("%v", err)
			}
			return tool.OK("%s", rt.Report())
		},
	}
}

// targetRepo resolves the 'repositorio' given to delegar to the root of that
// repository. The repository has to be inside the session's folder, symlinks
// resolved: the host reviews and commits there, and its file tools stay in
// that folder. Empty, or a path whose repository is the session's folder
// itself, returns "": the session's folder, as before 'repositorio' existed.
func targetRepo(ctx context.Context, ws *tool.Workspace, given string) (string, error) {
	given = strings.TrimSpace(given)
	if given == "" {
		return "", nil
	}
	outside := func(what string) error {
		return fmt.Errorf("%s fica fora da pasta da sessão (%s). delegar só trabalha em repositórios dentro dela, "+
			"porque é você quem revisa e commita, e as suas ferramentas de arquivo ficam presas a essa pasta", what, ws.Root())
	}
	dir, err := ws.Resolve(given, true)
	if errors.Is(err, tool.ErrOutsideWorkspace) {
		return "", outside(fmt.Sprintf("o repositório %q", given))
	}
	if err != nil {
		return "", fmt.Errorf("'repositorio' %q: %w", given, err)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("'repositorio' %q não é uma pasta que existe (%s)", given, dir)
	}
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%s não é um repositório git: %w", dir, err)
	}
	root, err := ws.Resolve(top, true)
	if errors.Is(err, tool.ErrOutsideWorkspace) {
		return "", outside(fmt.Sprintf("%s pertence ao repositório %s, que", dir, top))
	}
	if err != nil {
		return "", fmt.Errorf("raiz do repositório %s: %w", top, err)
	}
	if root == ws.Root() {
		return "", nil
	}
	return root, nil
}

func roleNames(roles map[string]role.Role) []string {
	names := make([]string, 0, len(roles))
	for name := range roles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
