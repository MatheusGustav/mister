# Mister — especificação da interface "Mata"

Especificação para implementar a interface de terminal do Mister em Go, com Bubble Tea, Lip Gloss e Bubbles (v2). Este arquivo é autossuficiente: quem implementa não precisa ver os desenhos, mas eles existem (telas C1 a C7 do canvas "Mister — interface Mata") e valem como referência visual quando houver dúvida.

Onde este documento e o código atual do Mister discordarem sobre o que o agente *faz* (fila, memória, papéis), vale o código. Este documento decide só o que aparece na tela e como se opera. A exceção é a seção 15: ali estão as mudanças no agente que esta interface pede e que o dono já aprovou.

## 1. Princípios

1. **Sem bordas.** Nada de caracteres de moldura. O que separa as coisas são blocos de cor de fundo em camadas e linhas em branco.
2. **Cor é estado.** Cada cor tem um papel fixo (seção 2). Nunca usar cor como enfeite, e nunca depender só da cor: todo estado tem também um glifo e uma palavra.
3. **Uma coluna.** A conversa ocupa a largura toda. Threads, memória e ajuda são telas inteiras que substituem a conversa, não painéis laterais.
4. **Nada pisca nem pula.** A barra de cima, o campo e o rodapé ficam sempre no mesmo lugar. Só o miolo rola.
5. **O rodapé sempre mostra as teclas que valem agora.**
6. **Tudo é grade de caracteres.** Truecolor, Unicode comum, sem imagens e sem depender de fonte especial (nada de Nerd Font ou Powerline).

## 2. Cores

| Nome | Hex | Uso |
|---|---|---|
| `chao` | `#0E1814` | fundo da tela |
| `s1` | `#16241E` | barra de cima, cartão de ferramentas, cartão de thread, blocos de lista |
| `s2` | `#1F3129` | mensagem do usuário, campo de texto, painel de detalhe |
| `s3` | `#2A4136` | item escolhido, gaveta de comandos, fundo de etiqueta neutra |
| `fila` | `#121E19` | cartão de thread na fila (mais apagado que `s1`) |
| `texto` | `#E4ECDF` | texto normal |
| `apagado` | `#94AB9E` | texto secundário sobre `chao`, `s1`, `s2`, `fila` |
| `apagado-s3` | `#A9BDB1` | texto secundário sobre `s3` (o `apagado` não tem contraste suficiente ali) |
| `ouro` | `#E9C46A` | marca, foco, cursor, memória, item escolhido em menu, aviso de limite |
| `folha` | `#A2D892` | sucesso, linhas adicionadas, etiqueta do Mister |
| `coral` | `#F4967A` | erro, thread que caiu, linhas removidas |
| `ceu` | `#8BCFE0` | em andamento, etiqueta do usuário e de thread |
| `diff-menos` | `#3A2420` | fundo da linha removida |
| `diff-mais` | `#1E3A26` | fundo da linha adicionada |

Texto sobre etiqueta colorida (`ouro`, `folha`, `coral`, `ceu`) é sempre `chao` em negrito.

Degradação: com perfil de 256 ou 16 cores, deixar o rebaixamento automático do Bubble Tea v2 agir. Com `NO_COLOR`, os blocos somem; por isso todo bloco precisa continuar legível só com as linhas em branco e as etiquetas entre colchetes (`[você]`, `[ok editar]`).

O tema é escuro e pinta o próprio fundo (`tea.View.BackgroundColor`), então não depende do tema do terminal.

## 3. Grade e espaçamento

- Margem lateral da tela: 2 colunas. Dentro de um bloco: mais 2 colunas.
- Entre blocos: exatamente 1 linha em branco.
- **Respiro de meia linha.** Todo bloco tem meia linha de fundo acima e abaixo do texto. Implementar com meios-blocos: uma linha de `▄` (cor do bloco sobre a cor de trás) antes, e uma de `▀` depois. Se der problema em algum terminal, o plano B aceito é trocar por uma linha inteira de respiro em cima e em baixo.
- Tamanho mínimo suportado: 80×24. Abaixo disso, mostrar só "terminal pequeno demais (mínimo 80×24)".
- Largura: o texto da conversa quebra na largura disponível; não centralizar nem limitar.

## 4. Glifos

`◈` marca · `›` campo · `◉` em andamento · `◇` memória consultada e fila · `◆` memória gravada · `✓` concluído · `✗` erro · `●` item de lista · `█` barra · `▁▂▃▄▅▆▇` gráfico de atividade · `…` reticências · `−` e `+` no diff.

"Em andamento" anima alternando `◉` e `○` a cada 500 ms (um único tique global, não um por componente).

## 5. Esqueleto de toda tela

```
 ◈ mister   ~/dev/painel  master                    sonnet-5.5 · contexto 38% · cache 91%     <- barra (s1)

 (miolo que rola)

 host  1 ◉  2 ◇  3 ✓                                                                          <- abas, só com threads
 ◉ trabalhando · 48 s · esc para parar                                                        <- só quando há trabalho
 › Escreva ao Mister…                                                                         <- campo (s2)
 / comandos   ↑ abas   @ arquivo   # lembrar   ? ajuda       memória ██████░░░░ 3,1 GB de 8 GB  <- rodapé
```

- **Barra:** etiqueta ` ◈ mister ` (ouro), pasta, branch (folha); à direita modelo, uso de contexto e taxa de cache. Nas telas internas, o lugar da pasta mostra onde se está: `memória`, `ajuda`, `thread 1 · rotas-api`.
- **Abas:** com pelo menos uma thread na sessão, a faixa de abas fica acima do campo na conversa do host e na thread aberta (seção 7).
- **Linha de trabalho:** aparece só enquanto o host trabalha; mostra o tempo e lembra do Esc.
- **Campo:** cresce até 6 linhas, depois rola por dentro. Texto de ajuda quando vazio: "Escreva ao Mister…" (na thread aberta, "Escreva à thread 1…").
- **Rodapé:** esquerda = teclas do contexto atual; os últimos pares somem quando falta espaço. Direita: na thread aberta, o estado dela (seção 7.2); nas outras telas, a memória do Mister com uma barra de 10 células contra o teto (ouro acima de 80%), ou `memória 3,1 GB · sem teto` quando não há limite. Com o cartão de permissão, o de pergunta ou a gaveta abertos, ou com o foco nas abas, o rodapé é só das teclas deles. O modo atual aparece na barra: `modo permissão` em apagado ou `modo automático` em ouro.

## 6. Conversa (tela C1)

Peças, na ordem em que aparecem:

- **Mensagem do usuário:** bloco `s2`. Linha 1: etiqueta ` você ` (ceu) e a hora em apagado. Depois o texto.
- **Memória consultada:** linha solta, sem bloco: etiqueta ` ◇ lembrou ` (ouro sobre s3), o texto da memória em itálico, e em apagado `· gravada em 12 nov · afinidade 0,87`. Quando o Mister grava: ` ◆ gravou ` (folha sobre s3) e o texto.
- **Resposta do host:** sem bloco, sobre o chão, recuada 2 colunas. Linha 1: etiqueta ` mister ` (folha) e a hora. Markdown renderizado:
  - títulos: negrito em ouro, sem `#`;
  - listas: `●` em folha;
  - código na linha: fundo `s1`, texto ouro, um espaço de cada lado;
  - bloco de código: bloco `s1` com a linguagem em apagado no canto direito da primeira linha;
  - negrito e itálico normais; links sublinhados em ceu.
- **Streaming:** o texto chega aos poucos com um cursor de bloco ouro no fim. Renderizar o markdown do que já chegou a cada atualização; um bloco de código ainda aberto aparece como código até fechar. Limitar a redesenho a no máximo 30 vezes por segundo.
- **Cartão de ferramentas:** um bloco `s1` por rajada de ferramentas seguidas. Cada ferramenta ocupa uma linha:
  - esquerda: etiqueta de estado + nome (` ◉ print `, ` ✓ editar `, ` ✗ terminal `) e o alvo (comando, arquivo, URL);
  - direita: resultado curto (`4,2 s`, `+3 −1`, `184 KB`, `tirando…`).
  - `editar` mostra o diff logo abaixo: número da linha em apagado, `−` em coral sobre `diff-menos`, `+` em folha sobre `diff-mais`. Até 8 linhas; além disso, "… mais 14 linhas · ctrl+o".
  - `terminal` mostra as últimas 5 linhas da saída só enquanto roda ou se falhou; ao terminar bem, recolhe para uma linha.
  - `print` mostra URL e tamanho (`390×844`) e, ao terminar, o peso do arquivo. Não há miniatura.
  - **Ctrl+O** expande ou recolhe todos os cartões da conversa (saída inteira, diff inteiro, caminho do arquivo do print).

## 7. Threads

### 7.1 (saiu)

O Mosaico (Ctrl+T, `/threads`), com os cartões, o espiar e o gráfico de atividade, saiu com a issue #11. As threads se consultam pelas abas acima do campo (7.2).

### 7.2 Abas, thread aberta (tela C4) e mensagem direta

**Abas.** Com pelo menos uma thread na sessão, uma faixa de abas fica acima do campo, na conversa do host e na thread aberta. Sem thread, a faixa não aparece.

```
  host  1 ◉  2 ◇  3 ✓  4 ✗                            <- na conversa do host
  host  1 ◉  2 ◇ form-cadastro  3 ✓  4 ✗              <- com a thread 2 aberta (nome em ouro)
  host  1 ◉  2 ◇ form-cadastro   3 ✓ docs-readme   4 ✗  <- navegando, a 3 escolhida (fundo claro)
```

- A primeira aba é `host`. Depois, uma por thread: número e sinal do estado na cor dele (`◉` ceu rodando, `◇` na fila ou esperando resposta, `✓` folha concluída, `✗` coral caiu ou parou).
- A aba aberta (o que está no miolo) é uma etiqueta ouro com o nome. A aba escolhida, enquanto se navega, tem fundo claro (`texto`) com letra `chao` em negrito, e também mostra o nome. Os nomes são cortados em 24 colunas.
- **Entrar:** ↑ no campo sobe pelas linhas do texto; na primeira linha, passa o foco às abas, na aba aberta. O cursor do campo some enquanto o foco está nas abas. Com a gaveta aberta ou o cartão de permissão expandido, o ↑ continua deles. Com o cartão de pergunta aberto, o ↑ escolhe a opção (campo vazio) ou fica no campo (campo com texto).
- **Nas abas:** ← → escolhem; Enter abre a escolhida (na aba `host`, volta à conversa do host); Esc ou ↓ voltam ao campo sem trocar. Qualquer outra tecla volta ao campo e vai para ele.
- Alt+1 … Alt+0 abrem a thread 1 a 10 de qualquer tela, sem passar pelas abas.
- Se as abas não cabem na largura, a faixa mostra uma janela em volta da escolhida (ou da aberta, fora da navegação), com `‹` e `›` em apagado do lado que tem mais.

**Thread aberta.**

- Barra: `thread 1 · rotas-api`; à direita tempo, memória e a worktree.
- Primeiro bloco (`s2`): etiqueta ` host pediu ` e a tarefa que o host passou.
- Depois, a conversa da própria thread com as mesmas peças da seção 6; a etiqueta de quem fala é ` thread 1 ` (ceu).
- Esc, com nada na frente (gaveta, cartão de permissão ou de pergunta, abas), para a thread aberta. Na conversa do host, o Esc segue a seção 11.

**Mensagem direta.** Com uma thread aberta, o que se envia vai para ela, não para o host. Os prefixos `/`, `#` e `!` funcionam como na conversa do host. A mensagem aparece na conversa da thread como ` você `, e a linha de aviso diz o que aconteceu com ela:

| Estado da thread | O que a mensagem faz |
|---|---|
| rodando | não para a thread: entra na próxima pausa entre ferramentas, depois dos resultados, como um bloco `[sistema] Mensagem do usuário escrita direto para você…`. Se a rodada termina sem outra ferramenta, a thread continua com a mensagem |
| na fila | vai junto quando ela começar |
| esperando resposta do host | é a resposta à pergunta dela |
| concluída, caída ou parada | ela volta a trabalhar com a mensagem (ou volta para a fila, se não houver vaga), pelo mesmo caminho do `continuar_thread` do host |
| worktree apagada | não vai: a mensagem volta ao campo e o aviso mostra o erro |

O host fica sabendo: na próxima mensagem dele entra o aviso `o usuário escreveu direto ao thread rotas-api (entra na próxima pausa entre ferramentas). Não repasse de novo; …`, com o texto. Se a mensagem não pode ser entregue, ela sai da conversa e volta ao campo, e o host não recebe aviso.

Se a thread para (Esc) com uma mensagem que chegou depois da última pausa, a mensagem não se perde: fica gravada na sessão, o relatório da thread diz que há uma mensagem não lida, e ela vai antes da próxima quando a thread voltar.

**Rodapé da thread aberta.** À esquerda, `esc para a thread · ↑ abas · enter envia à thread`. À direita, o que ela faz e o tamanho da conversa:

```
 ◉ terminal · go test ./api/... · 2m14 · conversa ████░░░░░░ 41% · 412 MB
```

- o que faz: a ferramenta atual e o alvo, `escrevendo…` ou `pensando…`; `esperando resposta do host` ou `na fila · esperando memória` em ouro; `concluída`, `caiu` ou `parou`;
- o tempo desde que começou (parado no fim, quando terminou);
- a conversa: o contexto da última chamada contra o ponto em que ela é resumida, em barra de 10 células (ouro acima de 80%) e em %;
- o tamanho do histórico, se couber. Sem espaço, o "o que faz" é cortado primeiro.

### 7.3 Avisos

Quando uma thread termina, cai ou sai da fila e o usuário está em outra tela, mostrar por 5 s uma linha no lugar da linha de trabalho: ` ✓ docs-readme terminou · alt+9 abre `. Sem janela flutuante.

## 8. Gaveta de comandos (tela C3) — `/` no começo da linha

Bloco `s3` que sobe logo acima do campo, sem cobrir a barra.

1. Título `Gaveta de comandos` em ouro; à direita a contagem.
2. Linha `recentes` com os 3 últimos comandos usados, como etiquetas.
3. Todos os comandos em 2 colunas (1 coluna com menos de 100 colunas): nome em negrito (13 colunas), descrição em `apagado-s3`, atalho à direita quando existe.
4. O item escolhido fica com fundo ouro e texto `chao`.

Digitar filtra por aproximação (as letras na ordem, não precisa ser o começo) e reordena pelos melhores. Setas escolhem, Tab completa o nome no campo, Enter executa, Esc fecha e mantém o que foi digitado. `/sair`, `/limpar` e `/parar` só rodam pelo Enter quando o que foi digitado é o começo do nome e de nenhum outro comando, ou quando a seta escolheu: `/sr` não fecha o Mister, e `/p` (também `/print` e `/papel`) não para tudo.

Comandos:

| Comando | O que faz | Atalho |
|---|---|---|
| `/fila` | põe o foco nas abas, na primeira thread da fila, e diz por que ela espera; Enter abre | |
| `/parar` | para tudo; `/parar 3` para só a thread 3 | Esc |
| `/print` | tira print de uma URL: `/print localhost:5173 390x844` | |
| `/memoria` | abre a tela de memória | |
| `/lembrar` | grava uma memória: `/lembrar texto` | `#` |
| `/papel` | lista e troca papéis (host, thread, outros) | |
| `/compactar` | resume a conversa e libera contexto | |
| `/limpar` | começa conversa nova | |
| `/retomar` | lista de conversas anteriores | |
| `/modelo` | lista os modelos da chave conectada, com o do host marcado `em uso`; Enter troca o modelo do host na sessão aberta | |
| `/esforco` | lista os níveis de esforço que o modelo do host aceita, com o atual marcado `em uso`; Enter troca | |
| `/custo` | tokens, cache e gasto da sessão | |
| `/tema` | troca o tema (por ora só Mata) | |
| `/config` | pesquisa web: `nativa da API` ou `Exa`, com a gravada marcada `atual`; Enter grava `pesquisa_web` no `config.json` (vale na próxima abertura). Mostra onde fica o arquivo, para os outros ajustes | |
| `/ajuda` | tela de ajuda | `?` |
| `/sair` | fecha o Mister | Ctrl+D |

Aceitar nomes sem acento e com acento (`/memoria` e `/memória`).

## 9. Memória (tela C5) — `/memoria`

- Barra: `memória`; à direita `128 memórias · 14 deste projeto`.
- Campo de busca (`s2`) no topo, já com o foco. À direita: `busca por significado · 5 resultados`. A busca usa o embedding que o Mister já tem.
- Filtros como etiquetas: `todas`, `deste projeto`, `usadas nesta conversa`, `gravadas hoje`. Tab troca.
- Esquerda: lista (`s1`), 2 linhas por memória: o texto e a afinidade (só quando há busca); embaixo, em apagado, data, `geral` ou `projeto`, quem gravou (`você gravou com #` ou `o Mister gravou`) e quantas vezes foi usada. A escolhida fica em `s3`.
- A lista traz só as notas que aparecem nesta sessão: as gerais e as do projeto desta pasta (seção 15.1).
- Direita (46 colunas, `s2`): a memória inteira, quando e onde foi gravada, se é geral ou do projeto, por quem, uso, e as teclas `e editar · d apagar · enter usar agora`.
- Com menos de 100 colunas, o painel da direita vai para baixo da lista.
- Apagar pede confirmação na própria linha: `apagar esta memória? s / n`.
- Uma "memória" nesta tela é uma nota (um arquivo `.md` por assunto, como o Mister já guarda). Os dados de data, projeto, autor e uso vêm dos campos novos da seção 15.1. Nota antiga sem esses campos mostra só a data da última alteração do arquivo e esconde o resto.

## 10. Ajuda (tela C6) e início (tela C7)

**Ajuda** (`?` com o campo vazio, ou `/ajuda`): dois blocos `s1` lado a lado com a tabela da seção 11, agrupada em Conversa, No começo da linha, Threads, Memória, Modo e Modelo. `?` ou Esc fecha.

**Início** (ao abrir, antes da primeira mensagem):

1. bloco `s1` de até 8 linhas com a arte ASCII já existente do comando `mister demo`, centralizada;
2. linha centralizada `Mister está pronto em ~/dev/painel` e, abaixo, em apagado, memórias, vagas livres e teto de memória;
3. dois blocos lado a lado: "Para começar" (`/`, `@`, `#`, ↑ abas das threads, `?`) e "Conversas recentes" (as 3 últimas, a primeira escolhida).

Some na primeira mensagem enviada.

## 11. Teclas

| Tecla | Onde | O que faz |
|---|---|---|
| Enter | campo | envia |
| Shift+Enter, Ctrl+J | campo | nova linha. Shift+Enter só funciona em terminais com o protocolo de teclado do Kitty; Ctrl+J funciona em todos. Aceitar também `\` + Enter |
| Esc | host trabalhando | para o host. Antes da primeira palavra da resposta, tira a mensagem da conversa e devolve o texto ao campo. Mostra por 2 s "esc de novo para parar as N threads" |
| Esc (de novo, em até 2 s) | threads rodando | para todas as threads |
| Esc Esc | tudo parado, campo vazio | volta à mensagem anterior para editar |
| Esc | gaveta, memória, ajuda | fecha e volta |
| Esc | abas | volta ao campo sem trocar de aba |
| Esc | thread aberta, nada na frente | para essa thread |
| ↑ ↓ | campo | sobem e descem pelas linhas do texto |
| ↑ | primeira linha do campo, com threads | entra nas abas, na aba aberta |
| ← → | abas | escolhem a aba |
| Enter | abas | abre a aba escolhida; na aba `host`, volta à conversa do host |
| ↓ | abas | volta ao campo sem trocar |
| Enter | thread aberta | envia a mensagem direto à thread (seção 7.2) |
| ↑ ↓ | cartão de pergunta, campo vazio | escolhem a opção (seção 15.3) |
| Enter | cartão de pergunta | responde a escolhida (escolha única) ou as marcadas (várias); com texto no campo, responde com o texto |
| 1 … 9 | cartão de pergunta, campo vazio | escolha única: responde com a opção; várias: marca ou desmarca; o último número vai para "Outra resposta" |
| Espaço | cartão de pergunta, várias, campo vazio | marca ou desmarca a opção escolhida |
| Esc | cartão de pergunta | dispensa a pergunta sem responder |
| Ctrl+R | campo | busca no histórico |
| Arrastar o mouse | qualquer | seleciona e copia ao soltar |
| Backspace, Delete | campo com texto selecionado | apaga o selecionado |
| Ctrl+V, botão do meio | campo | cola o último texto copiado |
| Roda do mouse | conversa | rola 3 linhas |
| PgUp PgDn | conversa | rola. Ao rolar para cima, o streaming para de puxar a tela para o fim; End volta ao fim |
| Ctrl+O | conversa | expande ou recolhe os cartões de ferramentas |
| Ctrl+L | qualquer | redesenha a tela |
| Ctrl+C | campo | limpa o campo; de novo em até 2 s, sai |
| Ctrl+D | campo vazio | sai |
| Shift+Tab | campo | modo: permissão ↔ automático |
| `/` `@` `#` `!` | começo da linha | comandos, arquivo, gravar memória, comando de terminal |
| `?` | campo vazio | ajuda |
| Alt+1 … Alt+0 | qualquer | abre a thread 1 a 10 |
| e, d, Ctrl+N | memória | editar, apagar, nova |
| Tab | memória | troca o filtro |

Saíram com a issue #11: Ctrl+T e o mosaico, Espaço (espiar), ← → para a thread vizinha, `x` (parar a thread: agora é Esc nela), `X` (parar todas: agora é Esc Esc no host) e `r` (tentar de novo: o host faz com `continuar_thread`, ou o usuário manda mensagem à thread caída). O ↑ não percorre mais o histórico: a última mensagem volta com Esc Esc, e o histórico inteiro com Ctrl+R.

Regra do Esc: ele sempre age sobre o que está na frente. Com uma tela, gaveta ou as abas abertas, fecha. Sem nada aberto e com trabalho rodando, para: na thread aberta, ela; na conversa do host, o host e, de novo, as threads. Nunca faz as duas coisas no mesmo toque.

Na memória, as letras soltas (e, d) e as setas só comandam a tela quando o campo está vazio; com texto no campo, vão para o texto e movem o cursor.

## 12. Bubble Tea, Lip Gloss e Bubbles

Confirmado nos anúncios da v2:

- caminhos de importação: `charm.land/bubbletea/v2`, `charm.land/lipgloss/v2`, `charm.land/bubbles/v2`;
- `View()` devolve `tea.View`; tela cheia, mouse, título da janela, cor de fundo e cursor são campos dela (`AltScreen`, `MouseMode`, `WindowTitle`, `BackgroundColor`, `Cursor`);
- teclado: `tea.KeyPressMsg`, comparar com `msg.String()` (`"shift+enter"`, `"ctrl+t"`, `"alt+1"`); pedir os recursos estendidos por `KeyboardEnhancements` e tratar a falta deles sem erro;
- colagem: `tea.PasteMsg`; área de transferência: `tea.SetClipboard`;
- atualização sincronizada da tela já vem ligada; rebaixamento de cores é automático.

Conferido na implementação (bubbletea v2.2.0): o campo de texto, o markdown e as camadas foram feitos no próprio pacote, sem Bubbles, Glamour nem Lip Gloss (seção 16).

Organização sugerida: um modelo raiz com barra, campo e rodapé, e um miolo que é uma destas telas: `inicio`, `conversa`, `thread`, `memoria`, `ajuda`. A gaveta, o cartão de permissão e as abas ficam entre o miolo e o campo. Todas as cores e glifos num único pacote de tema, sem hex espalhado pelo código. A interface só lê o estado do agente por mensagens (`tea.Msg`) vindas das goroutines; nunca bloquear o `Update`.

## 13. Ordem de implementação sugerida

1. Tema (cores, glifos, blocos com meia linha) e esqueleto: barra, campo, rodapé.
2. Conversa: mensagem do usuário, resposta com markdown em streaming, Esc para parar.
3. Cartões de ferramentas e Ctrl+O.
4. Gaveta de comandos com filtro.
5. Mosaico, thread aberta, faixa de threads e avisos.
6. Linhas de memória na conversa e tela de memória.
7. Ajuda e início.
8. Larguras menores, `NO_COLOR`, terminal pequeno.

## 14. Decisões do dono

- **Aprovado (issue #11, substitui o "campo fala só com o host" e o `x`):** sem tela separada para as threads; elas ficam nas abas acima do campo, com o host na primeira. Com uma thread aberta, o campo fala direto com ela, e o host recebe aviso. Esc para a thread aberta. Sem tecla de tentar de novo, sem espiar e sem gráfico de atividade.
- **Aprovado:** a memória passa a guardar data, projeto, autor e uso (seção 15.1).
- **Aprovado:** comandos em português.
- **Aprovado:** Shift+Tab alterna entre modo permissão e modo automático. Não há modo plano.
- **Aprovado:** no modo automático, quem barra as ações destrutivas ou irreversíveis é uma lista de regras fixas. Quando uma regra pega, o Mister pede permissão e Enter aprova (seção 15.2).
- **Aprovado (issue #10, substitui o cartão todo em `folha`):** o cartão de pedido de permissão na cor do campo (`s2`), como bloco separado acima do campo, igual à gaveta; o verde claro fica só na etiqueta (tela C8, seção 15.2).
- **Aprovado (issue #10):** o host pergunta ao usuário com opções (`perguntar_usuario`), no mesmo cartão: escolha única ou várias, "Outra resposta" digitada, Esc dispensa. Só o host; a thread continua perguntando ao host (seção 15.3).
- **Aprovado:** o Mister abre no modo automático; no modo permissão pede antes de escrever arquivo ou rodar comando; a primeira lista de regras é rascunho do Claude, para revisar no branch.

## 15. Mudanças no agente que esta interface pede

### 15.1 Dados das memórias

Cada nota ganha um cabeçalho no topo do arquivo:

```
---
criada: 2026-12-06T00:11:00-03:00
atualizada: 2026-12-06T00:11:00-03:00
projetos: [/home/matheus/dev/painel]
autores: [mister, voce]
escopo: projeto
---
```

- `projetos` e `autores` são listas, porque uma nota recebe acréscimos de vários projetos e de você ou do Mister. `voce` quando a nota veio do `#` ou do `/lembrar`; `mister` quando veio de `anotar_memoria`.
- `escopo` é `projeto` ou `geral`. A nota de projeto só aparece nas sessões abertas numa das pastas de `projetos` (na tela de memória, no `Recall`, no `buscar_memoria` e no aviso de nota parecida); a geral aparece em qualquer uma. Quem escolhe é o agente ao gravar: `anotar_memoria` grava do projeto, e com `geral: true` grava geral (fato da máquina, do ambiente ou do usuário); `reescrever_memoria` com `geral` troca o escopo. O `#` e o `/lembrar` gravam do projeto. Sessão sem pasta grava geral. Nota sem a linha `escopo` (todas as de antes) é geral. `buscar_memoria` com `todos_os_projetos` procura também nas notas dos outros projetos, marcadas com as pastas delas. Os nomes de arquivo continuam num espaço só: título que já é nota de projeto de outra pasta é recusado.
- O cabeçalho sai do texto antes de calcular o embedding (antes de `Chunk`), para não poluir a busca.
- O uso **não** vai na nota: gravar na nota muda a data de alteração e faria o índice recalcular o embedding a cada uso. Fica num arquivo à parte, `~/.mister/uso-memoria.json`, com `usos` e `ultimo_uso` por nota. Conta como uso a nota entrar por `Recall` ou ser lida por `buscar_memoria`.
- "Usadas nesta conversa" vem da sessão: a sessão guarda a lista das notas que entraram nela.
- Notas antigas sem cabeçalho: `criada` e `atualizada` saem da data do arquivo; `projetos` e `autores` ficam vazios até o próximo acréscimo.
- `buscar_memoria` ganha filtros opcionais `projeto` e `desde`, para o próprio agente achar as notas com facilidade.
- O atalho `#` e o `/lembrar` ainda não existem na linha de comando atual e entram junto com esta interface.
- O `/memory` atual (agentes, RAM, fila) deixa de existir: isso passa para as abas, o rodapé e o `/fila`; `/memoria` vira a tela de notas.

### 15.2 Modos permissão e automático

- **Modo permissão:** antes de uma ação arriscada, o Mister pergunta e você aprova ou nega.
- **Modo automático:** roda sem perguntar, exceto o que bate numa lista de regras fixas de ações destrutivas ou irreversíveis. Nesse caso a ação para e o Mister mostra o cartão de pedido de permissão; Enter aprova e a ação roda, Esc nega.
- A lista de regras ainda vai ser escrita. A checagem fica no `Authorizer`, por onde toda chamada de ferramenta já passa.
- Pedido vindo de uma thread: o cartão aparece na conversa do host com a etiqueta da thread, e só ela espera; as outras seguem.
- **Cartão (tela C8):** sobe logo acima do campo, como a gaveta, num bloco separado dele. Um bloco `s2` só (a cor do campo), com texto `texto`, sem amarelo. Linha 1: etiqueta `pedido de permissão` (folha em negrito sobre o s2), a regra que pegou e, à direita, quem pediu (`host` ou `thread 3`) e a posição na fila (`1 de 2`, contando permissões e perguntas). Depois: o que vai rodar, com o comando numa faixa `s1` com texto claro, como os recentes da gaveta; o motivo em uma linha; o próximo da fila, se houver (pedido ou pergunta); e as teclas, desenhadas como no rodapé (nome em `texto` negrito, descrição em apagado): `enter` aprova e roda, `esc` nega, `ctrl+o` mostra o comando inteiro. Aberto, o comando que não cabe rola com ↑ ↓ dentro do cartão, com a contagem de linhas acima e abaixo, e as teclas de responder ficam sempre à vista. Caracteres de controle do comando aparecem como símbolos (␛), para nada ficar escondido.
- Enquanto o cartão está aberto, a linha de trabalho mostra `◇ parado esperando permissão · 12 s · as outras threads seguem`, e a ferramenta no cartão de ferramentas aparece como ` ◇ terminal ` com `esperando você` em ouro.
- O Enter só aprova com o campo vazio. Com texto no campo, o Enter envia a mensagem e o pedido continua esperando; o rodapé avisa isso. Na memória, com texto na busca, o Enter busca. Um Enter dado menos de 0,6 s depois que o cartão aparece não aprova: era para o que estava na tela.
- Vários pedidos ao mesmo tempo formam uma fila e aparecem um por vez. Pedidos e perguntas (seção 15.3) estão na mesma fila, na ordem de chegada.

### 15.3 Perguntas do Mister ao usuário

O host pergunta ao usuário com a ferramenta `perguntar_usuario`: uma pergunta por chamada, de 2 a 6 opções, para regra de negócio ou escolha que é do usuário. A thread não tem essa ferramenta e continua perguntando ao host (`perguntar_host`).

```
  pergunta do Mister                                    host
  Onde a memória aparece na conversa do host?
  › 1  No rodapé, com a barra
    2  Só quando passar de 80%
    3  Em lugar nenhum
    4  Outra resposta (digite)
  ↑↓ escolher   enter responde   esc dispensa
```

- **Cartão:** o mesmo bloco `s2` do pedido de permissão, acima do campo. Linha 1: etiqueta `pergunta do Mister` (folha em negrito) e, à direita, quem pergunta e, com mais de um cartão esperando, `1 de N`. A pergunta em negrito, quebrada em até 3 linhas. As opções numeradas, uma por linha, cortadas com `…` se não cabem; a escolhida com `›` e em ouro negrito.
- **"Outra resposta (digite)"** é sempre a última opção, posta pelo Mister; o modelo não a manda. O que se escreve no campo com o cartão aberto é essa resposta: a opção passa a mostrar `Outra resposta: <texto>` e fica escolhida.
- **Escolha única:** ↑ ↓ escolhem e Enter responde; o número da opção (1 a 9) responde direto. Enter em "Outra resposta" sem texto pede para escrever.
- **Várias** (o modelo pede na chamada): cada opção tem `[ ]`; Espaço ou o número marcam e desmarcam, Enter confirma as marcadas. Sem nada marcado nem texto, o Enter avisa. Texto no campo responde junto com as marcadas.
- **Enter com texto no campo** responde com o texto, nos dois modos, e limpa o campo. Com o campo vazio, as setas, o Espaço e os números são do cartão; com texto, vão para o campo.
- **Esc** dispensa: o modelo recebe que o usuário dispensou a pergunta, sem resposta.
- O modelo recebe o número e o texto de cada opção escolhida, e o texto escrito, como resposta do usuário.
- Como no pedido de permissão, um Enter ou número dado menos de 0,6 s depois que o cartão aparece não responde.
- Enquanto o cartão está aberto, a linha de trabalho mostra `◇ parado esperando sua resposta · 12 s · as outras threads seguem`, e o rodapé mostra só as teclas do cartão.
- Sem a interface (chat de linha, testes), a ferramenta falha e diz ao modelo para fazer a pergunta na resposta, com as opções numeradas.
- Se o host para (Esc, sair) com a pergunta aberta, o cartão some sozinho.

## 16. Decisões tomadas na implementação

Tomadas no branch `interface`, sem o dono por perto. Cada uma é fácil de rever.

**Código**

- A interface fica em `internal/tui`. Depende só de `charm.land/bubbletea/v2` e `github.com/charmbracelet/x/ansi`. O pacote escreve os códigos de cor ele mesmo (`render.go`): os estilos aninhados da Lip Gloss apagam o fundo do bloco de fora, e blocos são tudo o que a Mata tem. O rebaixamento para 256/16 cores continua com o Bubble Tea.
- Campo de texto próprio (`editor.go`), não o textarea do Bubbles: o do Bubbles usa Ctrl+T e outras teclas da tela e desenha o próprio fundo.
- Markdown próprio (`markdown.go`), não o Glamour: cores da paleta e bloco de código aberto durante o streaming.
- No máximo 30 quadros por segundo (`tea.WithFPS(30)`).
- O comando `chat` usa a tela cheia quando entrada e saída são terminal. Com pipe, ou com `MISTER_LINHA=1`, segue o chat de linha de antes.
- `/limpar` e `/retomar` fecham a tela e o `chat` abre de novo com a sessão nova ou a escolhida.

**Tela**

- Barra com meia linha só embaixo (2 linhas), para sobrar altura em 80×24.
- A linha "lembrou" mostra a data em que a nota foi gravada, sem afinidade: o gancho novo do agente (`OnRecall`) entrega só os nomes. Lembrança de conversa anterior aparece como "conversa anterior".
- Terminal: a ferramenta não manda saída parcial, então o cartão mostra o tempo correndo; se falhar, as últimas 5 linhas.
- Print: URL e tamanho; ao terminar, quantos prints e o tempo. O peso do arquivo não chega à interface.
- Diff: o número da linha vem do arquivo lido depois da edição; se o trecho não for achado, a linha fica sem número.
- A memória do rodapé mostra heap + pilhas do processo contra o teto (`SetMemoryLimit`), nas duas pontas com a mesma unidade do resto da interface (`FormatBytes`). O tamanho de uma thread é o do histórico dela.
- Thread aberta: mostra o que a interface viu desde que abriu, com a tarefa no primeiro bloco.

**Abas e mensagem direta (issue #11)**

- ↓ na última linha do campo não faz nada: sem o ↑ no histórico, não há para onde o ↓ avançar. O ↑ entra nas abas na primeira linha lógica do texto (a que começa depois de um Enter), não na primeira linha quebrada pela largura.
- O foco nas abas vem antes dos cartões de permissão e de pergunta: com o foco nelas, Enter e Esc são das abas e não aprovam, negam nem respondem. Fora delas, o cartão continua na frente. Um número com o foco nas abas tira o foco delas e chega ao cartão de pergunta.
- Qualquer tecla que não seja das abas tira o foco delas e vai para o campo, para não prender quem começou a digitar.
- Com o cartão de permissão, o de pergunta ou a gaveta abertos, ou com o foco nas abas, o lado direito do rodapé some e fica só com as teclas deles (em 80 colunas, a memória ou o estado da thread cortariam o "esc volta ao campo").
- `/fila` deixou de abrir uma tela: põe o foco nas abas, na primeira da fila, e diz por que ela espera.
- Na thread aberta, a linha de trabalho do host não lembra do Esc, porque ali o Esc para a thread.
- A mensagem direta aparece na conversa da thread logo no envio; se o agente recusa (thread que não existe, worktree apagada), ela sai da conversa e volta ao campo.
- No agente: a caixa de entrada de cada thread é uma lista com mutex (`Agent.inbox`). As mensagens entram depois dos `tool_result` da rodada, juntas num bloco `[sistema]`. Se a rodada acaba sem ferramenta e há mensagem na caixa, o laço continua com ela. Se a thread termina (parada ou com erro) com mensagem na caixa, ela vai para `Pending` na sessão e o relatório avisa.
- A resposta a uma pergunta da thread (`perguntar_host`) agora diz se veio do usuário ou do host, e a thread sabe disso.
- Mensagem a uma thread concluída, caída ou parada usa o mesmo caminho do `continuar_thread` (`wakeUp`: fila, vaga e gravação da sessão).
- `NO_COLOR`: sem nenhum código de cor, etiquetas entre colchetes e meias linhas trocadas por espaço.

**Comandos**

- `/print url tamanho` pede o print ao host, que usa a ferramenta dele.
- `/compactar` só explica: a compactação já é automática, e forçar de fora pediria mexer no laço do agente.
- `/papel` informa; trocar o papel pede abrir com `--agente`.
- `/modelo` pergunta ao provedor, fora do laço da tela, os modelos que a chave alcança (flash `consultando os modelos…`). Entram os ativos e os descontinuados, estes com `(descontinuado)` na descrição; os aposentados ficam de fora. A gaveta mostra o id do modelo e o nome, com o do host marcado `em uso` e já escolhido. Enter troca o modelo do host a partir do próximo pedido ao provedor, mesmo no meio de um turno, e o host recebe na mensagem seguinte o aviso `o usuário trocou o seu modelo para X (esforço Y)`. As threads continuam com o modelo que o host escolhe ao delegar. Se a consulta falha (sem rede, chave inválida), um flash diz o erro e que o host continua com o modelo atual. Provedor que não lista os modelos: o `/modelo` mostra o modelo do host e manda abrir com `--modelo`.
- `/esforco` (ou `/esforço`) lista só os níveis que o modelo do host aceita, segundo a última lista do `/modelo` (o primeiro `/esforco` da sessão consulta o provedor). Modelo sem nível de esforço: um flash diz isso. Se o modelo escolhido no `/modelo` não aceita o esforço atual, o esforço volta ao do papel do host, ou ao padrão do modelo quando o novo também não aceita esse, e um flash avisa.
- O modelo e o esforço escolhidos ficam gravados só na sessão aberta e voltam quando ela é retomada; `--modelo` na retomada vence o gravado. Sessão nova usa o padrão da configuração.
- `/config` abre a gaveta "Pesquisa web" com `nativa da API` (grava `"auto"`) e `Exa` (grava `"exa"`), a que está no `config.json` marcada `atual` e já escolhida; sem arquivo ou sem a chave, vale `auto`. Enter grava só a chave `pesquisa_web`: as outras chaves ficam como estão, na mesma ordem, e o arquivo ausente nasce só com ela. A troca é atômica (arquivo temporário e rename). Um flash avisa que vale na próxima vez que o Mister abrir; a sessão aberta não muda. Provedor sem pesquisa nativa: a gaveta diz isso, e a escolha continua gravável. `config.json` com JSON inválido: a gaveta não abre (ou a gravação é recusada) e um flash mostra o erro. A última linha da gaveta diz onde fica o arquivo, para os outros ajustes.
- `/custo` mostra tokens e cache, sem dinheiro: o preço muda com o modelo e o provedor.
- `#` e `/lembrar` gravam com autor "você"; o título é feito das 6 primeiras palavras.
- `!comando` roda `bash -c` na pasta do projeto por até 2 minutos, do mesmo jeito que o terminal do agente (o tempo esgotado derruba também os processos filhos, e a saída tem teto), sem passar pelas regras (quem digitou é o usuário). A saída vai ao host junto com a próxima mensagem.
- Ctrl+C limpa o campo e, de novo em 2 s, sai, mesmo com o host trabalhando. Parar o host é com Esc.
- Esc antes da primeira palavra da resposta (texto ou ferramenta) devolve a mensagem: ela sai da tela e do histórico do host, em memória e no disco, e o texto volta ao campo, acima do que foi escrito depois. Os avisos de thread que foram com ela vão com a próxima, e as notas da memória que ela trouxe podem vir de novo. Se a primeira mensagem da sessão volta, a próxima leva de novo o preâmbulo.

**Seleção**

- O Mister cuida do mouse (`MouseModeCellMotion`): a seleção do próprio terminal passa a pedir Shift na maioria dos terminais. Arrastar seleciona como no terminal, linha após linha; ao soltar, copia.
- Selecionado dentro do campo, copia o texto do campo, sem margem; Backspace ou Delete apagam o trecho. Qualquer outra tecla desfaz a seleção.
- Fora do campo, copia o que está na tela: sem as meias linhas dos blocos, sem a margem comum às linhas e com no máximo uma linha vazia seguida. Só o que está visível.
- Cópia e Ctrl+V usam `wl-copy` e `wl-paste` no Wayland. Sem eles, a cópia vai pelo terminal (OSC 52) e o Ctrl+V cola o último texto copiado no próprio Mister.
- Com `NO_COLOR`, a seleção não aparece na tela, mas copia do mesmo jeito.

**Memória**

- Digitar na tela de memória filtra pelo texto; Enter faz a busca por significado (o embedding é local e lento para rodar a cada tecla).
- Enter numa nota coloca a nota no campo, para usar na próxima mensagem. `e` edita no campo de baixo e Enter salva como sua; Ctrl+N abre o campo com `#`.
- Cabeçalho das notas com listas em JSON (`["/home/m/dev/painel"]`); listas escritas à mão (`[a, b]`) também são lidas.

**Permissão**

- O modo começa no automático. A lista de regras está em `internal/permission/rules.go` e erra para o lado de perguntar: apagar dentro da pasta de trabalho é livre, `/tmp` é livre para redirecionar saída, `pkill` por nome pergunta.
- Caminho escrito com variável ou substituição (`$HOME/x`, `"$f"`, `$(pwd)`) pergunta quando é alvo de `rm`, `chmod` e parentes, redirecionamento, `tee`, ou das escritas abaixo: a regra não sabe para onde ele aponta. O mesmo vale para os arquivos que `xargs` lê da entrada e para o programa cujo nome o shell monta (`$EDITOR x`, `$(printf rm)`). Decidido pelo dono; um classificador melhor fica para depois (issue #7).
- "Escrever fora da pasta" pega também copiar por cima (`cp`, `install`, `ln`), mover (`mv`), esvaziar (`truncate`), editar (`sed -i`) e `rsync` para fora da pasta ou para outra máquina. Chaves (`{a,b}`) são expandidas antes de olhar o caminho.
- "Comandos que a regra não vê": um shell lendo comandos da entrada (`echo ... | bash`, `bash <<< ...`) ou `sh -c`/`eval` aninhados além de 3 camadas perguntam.
- Um cartão por vez na tela; os outros esperam, e o cartão mostra "1 de N". Pedidos de permissão e perguntas formam uma fila só, na ordem de chegada (um número de chegada em cada cartão); o "Depois deste" do pedido mostra também uma pergunta.
- O chat de linha não tem como perguntar: nele, o que uma regra pega é recusado e o agente é avisado para mostrar o comando ao usuário.

**Ambiente**

- O ambiente onde isso foi feito não alcança o proxy de módulos do Go. O `go.sum` das dependências novas saiu de um `go mod tidy` num workflow temporário, que foi apagado no commit seguinte. O CI do repositório (gofmt, vet, testes com race) passa no branch.
