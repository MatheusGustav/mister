package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MatheusGustav/mister/internal/tool"
)

// askUser runs perguntar_usuario as agent id with raw as its input.
func askUser(t *testing.T, s *session, ctx context.Context, id, raw string) tool.Result {
	t.Helper()
	ask, ok := s.rt.opts.Registry.Get(AskUserTool)
	if !ok {
		t.Fatalf("%s não está registrada", AskUserTool)
	}
	return ask.Run(ctx, &tool.Env{AgentID: id}, json.RawMessage(raw))
}

func TestAskUser_Refuses(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(), nil, nil)
	asked := 0
	s.rt.SetQuestioner(func(context.Context, Question) (Answer, error) {
		asked++
		return Answer{Chosen: []int{0}}, nil
	})
	tests := []struct {
		name, id, raw, want string
	}{
		{"thread", "issue-10", `{"pergunta":"qual?","opcoes":["a","b"]}`, "só o host pergunta ao usuário"},
		{"pergunta vazia", HostID, `{"pergunta":"  ","opcoes":["a","b"]}`, "'pergunta' veio vazia"},
		{"uma opção", HostID, `{"pergunta":"qual?","opcoes":["a"]}`, "mande de 2 a 6 opções (vieram 1)"},
		{"sem opções", HostID, `{"pergunta":"qual?"}`, "mande de 2 a 6 opções (vieram 0)"},
		{"sete opções", HostID, `{"pergunta":"qual?","opcoes":["1","2","3","4","5","6","7"]}`, "mande de 2 a 6 opções (vieram 7)"},
		{"opção vazia", HostID, `{"pergunta":"qual?","opcoes":["a"," \n "]}`, "a opção 2 veio vazia"},
		{"campo a mais", HostID, `{"pergunta":"qual?","opcoes":["a","b"],"outra":true}`, "outra"},
	}
	for _, tt := range tests {
		res := askUser(t, s, context.Background(), tt.id, tt.raw)
		if !res.IsError || !strings.Contains(res.Content, tt.want) {
			t.Errorf("%s: quero erro com %q, veio %+v", tt.name, tt.want, res)
		}
	}
	if asked != 0 {
		t.Errorf("nada disso deveria chegar à tela; chegaram %d", asked)
	}
}

func TestAskUser_WithoutScreenFails(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(), nil, nil)
	res := askUser(t, s, context.Background(), HostID, `{"pergunta":"qual?","opcoes":["a","b"]}`)
	if !res.IsError || !strings.Contains(res.Content, "esta tela não mostra o cartão de pergunta") {
		t.Errorf("sem tela, a ferramenta deveria falhar dizendo o que fazer: %+v", res)
	}
}

func TestAskUser_Answers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		raw    string
		answer Answer
		multi  bool
		want   []string
		reject []string
	}{
		{
			name:   "uma",
			raw:    `{"pergunta":"Onde a memória aparece?","opcoes":["No rodapé","  Só  quando\npassar de 80% ","Em lugar nenhum"]}`,
			answer: Answer{Chosen: []int{1}},
			want:   []string{"Resposta do usuário:", "2. Só quando passar de 80%"},
			reject: []string{"1. No rodapé", "Outra resposta"},
		},
		{
			name:   "várias",
			raw:    `{"pergunta":"Quais telas?","opcoes":["conversa","memória","ajuda"],"varias":true}`,
			answer: Answer{Chosen: []int{0, 2}},
			multi:  true,
			want:   []string{"1. conversa\n3. ajuda"},
			reject: []string{"memória\n"},
		},
		{
			name:   "texto",
			raw:    `{"pergunta":"Qual nome?","opcoes":["a","b"]}`,
			answer: Answer{Text: "  nenhum dos dois, chame de c  "},
			want:   []string{"Resposta do usuário:\nOutra resposta, escrita por ele: nenhum dos dois, chame de c"},
		},
		{
			name:   "marcas e texto",
			raw:    `{"pergunta":"Quais?","opcoes":["a","b"],"varias":true}`,
			answer: Answer{Chosen: []int{1}, Text: "e também d"},
			multi:  true,
			want:   []string{"2. b\nOutra resposta, escrita por ele: e também d"},
		},
		{
			name:   "dispensada",
			raw:    `{"pergunta":"Qual?","opcoes":["a","b"]}`,
			answer: Answer{Dismissed: true},
			want:   []string{"O usuário dispensou a pergunta, sem responder."},
			reject: []string{"Resposta do usuário"},
		},
		{
			name:   "vazia conta como dispensada",
			raw:    `{"pergunta":"Qual?","opcoes":["a","b"]}`,
			answer: Answer{Text: "   "},
			want:   []string{"O usuário dispensou a pergunta"},
		},
	}
	for _, tt := range tests {
		s := newSession(t, testConfig(), nil, nil)
		var got Question
		s.rt.SetQuestioner(func(_ context.Context, q Question) (Answer, error) {
			got = q
			return tt.answer, nil
		})
		res := askUser(t, s, context.Background(), HostID, tt.raw)
		if res.IsError {
			t.Errorf("%s: não deveria falhar: %s", tt.name, res.Content)
			continue
		}
		for _, w := range tt.want {
			if !strings.Contains(res.Content, w) {
				t.Errorf("%s: o resultado deveria ter %q:\n%s", tt.name, w, res.Content)
			}
		}
		for _, r := range tt.reject {
			if strings.Contains(res.Content, r) {
				t.Errorf("%s: o resultado não deveria ter %q:\n%s", tt.name, r, res.Content)
			}
		}
		if got.AgentID != HostID || got.Multi != tt.multi || len(got.Options) < 2 {
			t.Errorf("%s: a tela recebeu %+v", tt.name, got)
		}
		for _, o := range got.Options {
			if strings.Contains(o, "Outra resposta") || o != strings.Join(strings.Fields(o), " ") {
				t.Errorf("%s: a opção chega numa linha só, sem a Outra resposta: %q", tt.name, o)
			}
		}
	}
}

func TestAskUser_StoppedWhileWaiting(t *testing.T) {
	t.Parallel()
	s := newSession(t, testConfig(), nil, nil)
	s.rt.SetQuestioner(func(ctx context.Context, _ Question) (Answer, error) {
		<-ctx.Done()
		return Answer{}, ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := askUser(t, s, ctx, HostID, `{"pergunta":"qual?","opcoes":["a","b"]}`)
	if !res.IsError || !strings.Contains(res.Content, "a pergunta ficou sem resposta: context canceled") {
		t.Errorf("parado no meio, a ferramenta deveria dizer que ficou sem resposta: %+v", res)
	}
}
