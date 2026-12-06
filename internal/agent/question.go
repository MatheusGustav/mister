package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/MatheusGustav/mister/internal/tool"
)

// AskUserTool is the tool the host asks the user a question with options.
const AskUserTool = "perguntar_usuario"

const (
	minOptions = 2
	maxOptions = 6
)

// Question is what the host asks the user: one question and its options. The
// screen adds the "other answer" itself; it is not one of the Options.
type Question struct {
	AgentID string
	Text    string
	Options []string
	Multi   bool
}

// Answer is what the user did with a Question: the options chosen (indexes
// into Options), what was typed instead, or that it was dismissed.
type Answer struct {
	Chosen    []int
	Text      string
	Dismissed bool
}

// Questioner puts a Question on the screen and waits for the user.
type Questioner func(ctx context.Context, q Question) (Answer, error)

// SetQuestioner sets who asks the user. With none (the line chat, the tests),
// perguntar_usuario fails.
func (rt *Runtime) SetQuestioner(q Questioner) {
	rt.askMu.Lock()
	rt.questioner = q
	rt.askMu.Unlock()
}

func (rt *Runtime) getQuestioner() Questioner {
	rt.askMu.RLock()
	defer rt.askMu.RUnlock()
	return rt.questioner
}

func (rt *Runtime) askUserTool() tool.Tool {
	type input struct {
		Pergunta string   `json:"pergunta"`
		Opcoes   []string `json:"opcoes"`
		Varias   bool     `json:"varias"`
	}
	return tool.Tool{
		Name: AskUserTool,
		Description: "Põe na tela um cartão com uma pergunta e opções numeradas, e espera o usuário escolher. " +
			"Use para regra de negócio (regra, plano, preço, o que o cliente final vê e paga) ou escolha que é do usuário, não para escolha técnica: essa você decide. " +
			fmt.Sprintf("Uma pergunta por chamada, curta, com de %d a %d opções curtas. ", minOptions, maxOptions) +
			"O Mister acrescenta sozinho a última opção, \"Outra resposta\", em que o usuário escreve o que quiser; não a mande. " +
			"Com 'varias' true o usuário marca quantas quiser; sem ele, escolhe uma. " +
			"A resposta vem com o número e o texto das opções escolhidas, ou com o texto que ele escreveu. Ele também pode dispensar a pergunta sem responder.",
		Schema: tool.Object([]string{"pergunta", "opcoes"}, map[string]any{
			"pergunta": tool.Str("a pergunta, curta, com o que o usuário precisa saber para responder"),
			"opcoes": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": fmt.Sprintf("de %d a %d opções curtas, uma linha cada, sem \"Outra resposta\"", minOptions, maxOptions),
			},
			"varias": map[string]any{
				"type":        "boolean",
				"description": "true se o usuário pode marcar mais de uma opção (padrão: false, uma só)",
			},
		}),
		Run: func(ctx context.Context, env *tool.Env, raw json.RawMessage) tool.Result {
			if env.AgentID != HostID {
				return tool.Fail("só o host pergunta ao usuário; um thread pergunta ao host com %s.", AskHostTool)
			}
			in, err := tool.Decode[input](raw)
			if err != nil {
				return tool.Fail("%v", err)
			}
			question := strings.TrimSpace(in.Pergunta)
			if question == "" {
				return tool.Fail("'pergunta' veio vazia.")
			}
			options := make([]string, len(in.Opcoes))
			for i, o := range in.Opcoes {
				options[i] = strings.Join(strings.Fields(o), " ")
				if options[i] == "" {
					return tool.Fail("a opção %d veio vazia.", i+1)
				}
			}
			if len(options) < minOptions || len(options) > maxOptions {
				return tool.Fail("mande de %d a %d opções (vieram %d); o Mister acrescenta \"Outra resposta\" sozinho.", minOptions, maxOptions, len(options))
			}
			ask := rt.getQuestioner()
			if ask == nil {
				return tool.Fail("esta tela não mostra o cartão de pergunta. Faça a pergunta na sua resposta, com as opções numeradas.")
			}
			ans, err := ask(ctx, Question{AgentID: env.AgentID, Text: question, Options: options, Multi: in.Varias})
			if err != nil {
				return tool.Fail("a pergunta ficou sem resposta: %v", err)
			}
			if text := answerText(options, ans); text != "" {
				return tool.OK("Resposta do usuário:\n%s", text)
			}
			return tool.OK("O usuário dispensou a pergunta, sem responder.")
		},
	}
}

// answerText writes the answer for the model, one line per chosen option and
// the typed text last; "" when there is no answer.
func answerText(options []string, ans Answer) string {
	if ans.Dismissed {
		return ""
	}
	var lines []string
	for _, i := range ans.Chosen {
		if i >= 0 && i < len(options) {
			lines = append(lines, fmt.Sprintf("%d. %s", i+1, options[i]))
		}
	}
	if text := strings.TrimSpace(ans.Text); text != "" {
		lines = append(lines, "Outra resposta, escrita por ele: "+text)
	}
	return strings.Join(lines, "\n")
}
