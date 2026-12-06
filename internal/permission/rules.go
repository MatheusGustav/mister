package permission

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Rule is one kind of shell command that stops for the user in automatic
// mode: something that destroys data, cannot be undone, or acts outside the
// work folder.
type Rule struct {
	// Name is how the permission card names the rule.
	Name string
	// Reason says, in one line, what the command can do.
	Reason string
	// raw looks at the whole command line, for patterns that cross pipes.
	raw *regexp.Regexp
	// cmd looks at one simple command at a time, already split into words.
	cmd func(c command) bool
}

// command is one simple command of a command line, with the folder it runs
// in: the work folder, unless a cd before it in the same line moved away.
type command struct {
	args []string
	// redirects are the files written with > or >>.
	redirects []string
	// cwd is where the command runs; "" when a cd went somewhere unknown.
	cwd string
	// root is the work folder.
	root string
}

func (c command) prog() string {
	if len(c.args) == 0 {
		return ""
	}
	return filepath.Base(c.args[0])
}

// Match returns the first rule a command line breaks. root is the work folder
// of the agent; "" when unknown.
func Match(rules []Rule, line, root string) (Rule, bool) {
	if strings.TrimSpace(line) == "" {
		return Rule{}, false
	}
	cmds := parseLine(line, root)
	for _, r := range rules {
		if r.raw != nil && r.raw.MatchString(line) {
			return r, true
		}
		if r.cmd != nil {
			for _, c := range cmds {
				if r.cmd(c) {
					return r, true
				}
			}
		}
	}
	return Rule{}, false
}

// DefaultRules is the list the Mister starts with. It errs on the side of
// asking: a question too many costs an Enter, a command too few can cost the
// work of a week.
func DefaultRules() []Rule {
	return []Rule{
		{
			Name:   "baixar e rodar script",
			Reason: "roda um script baixado da internet sem ninguém ler",
			raw:    regexp.MustCompile(`(?i)(\b(curl|wget)\b[^\n|;&]*\|\s*(sudo\s+)?(ba|z|da|k|fi)?sh\b|\b(curl|wget)\b[^\n|;&]*\|\s*(sudo\s+)?(python3?|node|perl|ruby)\b|\b(ba|z|da)?sh\s+(-c\s+)?["']?(\$\(|<\()\s*(curl|wget)\b)`),
		},
		{
			Name:   "comando como root",
			Reason: "roda com poder de administrador, fora do alcance da pasta de trabalho",
			cmd:    func(c command) bool { return inSet(c.prog(), "sudo", "doas", "su", "pkexec", "run0") },
		},
		{
			Name:   "apagar fora da pasta",
			Reason: "apaga arquivos fora da pasta de trabalho, ou a pasta inteira, sem lixeira",
			cmd:    rmOutside,
		},
		{
			Name:   "apagar com find",
			Reason: "find apagando a partir de uma pasta fora da de trabalho, sem lixeira",
			cmd:    findDeleteOutside,
		},
		{
			Name:   "push forçado",
			Reason: "reescreve ou apaga o histórico do remoto, e não tem volta",
			cmd:    gitForcePush,
		},
		{
			Name:   "descartar alterações",
			Reason: "joga fora mudanças que ainda não foram commitadas, ou histórico local, sem volta",
			cmd:    gitDiscard,
		},
		{
			Name:   "disco ou sistema",
			Reason: "mexe no disco, desliga a máquina ou derruba processos que não são do Mister",
			cmd:    systemLevel,
		},
		{
			Name:   "gravar em disco direto",
			Reason: "escreve direto num dispositivo e destrói o que está nele",
			raw:    regexp.MustCompile(`>\s*/dev/(sd|nvme|hd|vd|xvd|mmcblk|disk)`),
		},
		{
			Name:   "fork bomb",
			Reason: "trava a máquina criando processos sem fim",
			raw:    regexp.MustCompile(`:\s*\(\s*\)\s*\{[^}]*:\s*\|\s*:`),
		},
		{
			Name:   "permissões fora da pasta",
			Reason: "muda dono ou permissões de arquivos fora da pasta de trabalho",
			cmd:    chmodOutside,
		},
		{
			Name:   "escrever fora da pasta",
			Reason: "sobrescreve um arquivo fora da pasta de trabalho",
			cmd:    redirectOutside,
		},
		{
			Name:   "apagar dados de banco",
			Reason: "apaga tabelas ou dados de um banco, sem volta",
			raw:    regexp.MustCompile(`(?i)(\bdrop\s+(table|database|schema|collection)\b|\btruncate\s+(table\s+)?["\w]|\bdelete\s+from\s+["\w.]+\s*(;|"|'|$)|\bdropdb\b|\bflushall\b|\bflushdb\b|\.drop\(\))`),
		},
		{
			Name:   "publicar ou apagar fora daqui",
			Reason: "publica ou apaga algo fora desta máquina (pacote, repositório, release, merge)",
			cmd:    publishes,
		},
		{
			Name:   "apagar dados do docker",
			Reason: "apaga volumes ou imagens do docker, com os dados dentro",
			cmd:    dockerPrune,
		},
	}
}

func inSet(s string, set ...string) bool {
	for _, v := range set {
		if s == v {
			return true
		}
	}
	return false
}

// hasFlag reports whether a short flag letter appears in any -xyz group, or
// a long flag is present.
func hasFlag(args []string, short string, long ...string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if strings.HasPrefix(a, "--") {
			name, _, _ := strings.Cut(a, "=")
			if inSet(name, long...) {
				return true
			}
			continue
		}
		if short != "" && strings.HasPrefix(a, "-") && len(a) > 1 && strings.ContainsAny(a[1:], short) {
			return true
		}
	}
	return false
}

// operands are the arguments that are not flags.
func operands(args []string) []string {
	var out []string
	ended := false
	for _, a := range args {
		if !ended && a == "--" {
			ended = true
			continue
		}
		if !ended && strings.HasPrefix(a, "-") && a != "-" {
			continue
		}
		out = append(out, a)
	}
	return out
}

// where says where a path points, seen from the command's folder.
type where int

const (
	inside where = iota
	// whole is the work folder itself, or everything in it.
	whole
	outside
	// unknown has variables or substitutions that only the shell resolves.
	unknown
)

func locate(c command, target string) where {
	if target == "" {
		return inside
	}
	if strings.ContainsAny(target, "$`") {
		return unknown
	}
	var path string
	switch {
	case target == "~" || strings.HasPrefix(target, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return unknown
		}
		path = filepath.Join(home, strings.TrimPrefix(target, "~"))
	case strings.HasPrefix(target, "~"):
		return outside // ~user
	case filepath.IsAbs(target):
		path = filepath.Clean(target)
	case c.cwd == "":
		return unknown
	default:
		path = filepath.Join(c.cwd, target)
	}
	if c.root == "" {
		// With no work folder known, only relative paths are taken as inside.
		if filepath.IsAbs(target) || strings.HasPrefix(target, "~") {
			return outside
		}
		return inside
	}
	root := filepath.Clean(c.root)
	if path == root {
		return whole
	}
	base := filepath.Base(path)
	if filepath.Dir(path) == root && strings.Trim(base, "*.") == "" && strings.Contains(base, "*") {
		return whole
	}
	if strings.HasPrefix(path, root+string(filepath.Separator)) {
		return inside
	}
	return outside
}

// rmOutside: rm that reaches outside the work folder, or a recursive rm of
// the whole folder or of a path only the shell knows.
func rmOutside(c command) bool {
	if c.prog() != "rm" {
		return false
	}
	recursive := hasFlag(c.args[1:], "rR", "--recursive")
	for _, t := range operands(c.args[1:]) {
		switch locate(c, t) {
		case outside:
			return true
		case whole, unknown:
			if recursive {
				return true
			}
		}
	}
	return false
}

func findDeleteOutside(c command) bool {
	if c.prog() != "find" {
		return false
	}
	deletes := false
	for i, a := range c.args {
		if a == "-delete" || ((a == "-exec" || a == "-execdir" || a == "-ok") && i+1 < len(c.args) && inSet(filepath.Base(c.args[i+1]), "rm", "shred", "unlink")) {
			deletes = true
		}
	}
	if !deletes {
		return false
	}
	starts := 0
	for _, a := range c.args[1:] {
		if strings.HasPrefix(a, "-") || a == "(" || a == "!" {
			break
		}
		starts++
		if w := locate(c, a); w == outside || w == unknown {
			return true
		}
	}
	return starts == 0 && c.cwd == ""
}

// gitArgs returns the git subcommand and its arguments, skipping the global
// options before it.
func gitArgs(c command) (string, []string) {
	if c.prog() != "git" {
		return "", nil
	}
	args := c.args[1:]
	for len(args) > 0 {
		a := args[0]
		switch {
		case inSet(a, "-C", "-c", "--git-dir", "--work-tree", "--namespace"):
			if len(args) < 2 {
				return "", nil
			}
			args = args[2:]
		case strings.HasPrefix(a, "-"):
			args = args[1:]
		default:
			return a, args[1:]
		}
	}
	return "", nil
}

func gitForcePush(c command) bool {
	sub, args := gitArgs(c)
	if sub != "push" {
		return false
	}
	if hasFlag(args, "fd", "--force", "--force-with-lease", "--force-if-includes", "--mirror", "--delete", "--prune") {
		return true
	}
	for _, a := range operands(args) {
		if strings.HasPrefix(a, "+") || strings.HasPrefix(a, ":") {
			return true
		}
	}
	return false
}

func gitDiscard(c command) bool {
	sub, args := gitArgs(c)
	switch sub {
	case "reset":
		return hasFlag(args, "", "--hard", "--merge", "--keep")
	case "clean":
		return hasFlag(args, "f", "--force")
	case "checkout":
		for i, a := range args {
			if a == "--" && i+1 < len(args) {
				return true
			}
		}
		ops := operands(args)
		return hasFlag(args, "f", "--force") || (len(ops) == 1 && ops[0] == ".")
	case "restore":
		staged := hasFlag(args, "S", "--staged")
		worktree := hasFlag(args, "W", "--worktree")
		return !staged || worktree
	case "stash":
		ops := operands(args)
		return len(ops) > 0 && inSet(ops[0], "drop", "clear")
	case "branch":
		return hasFlag(args, "D", "") || (hasFlag(args, "d", "--delete") && hasFlag(args, "f", "--force"))
	case "reflog":
		ops := operands(args)
		return len(ops) > 0 && inSet(ops[0], "expire", "delete")
	case "filter-branch", "filter-repo":
		return true
	case "update-ref":
		return hasFlag(args, "d", "")
	case "gc":
		return hasFlag(args, "", "--prune")
	}
	return false
}

func systemLevel(c command) bool {
	prog := c.prog()
	switch {
	case strings.HasPrefix(prog, "mkfs"):
		return true
	case inSet(prog, "fdisk", "sfdisk", "cfdisk", "gdisk", "sgdisk", "parted", "wipefs", "shred", "mkswap", "swapoff", "cryptsetup",
		"shutdown", "reboot", "poweroff", "halt", "init", "telinit", "killall", "killall5"):
		return true
	case prog == "dd":
		for _, a := range c.args[1:] {
			if strings.HasPrefix(a, "of=") {
				if t := strings.TrimPrefix(a, "of="); t != "/dev/null" && locate(c, t) != inside {
					return true
				}
			}
		}
	case prog == "systemctl":
		ops := operands(c.args[1:])
		return len(ops) > 0 && inSet(ops[0], "stop", "disable", "mask", "kill", "poweroff", "reboot", "halt", "suspend", "hibernate", "isolate")
	case prog == "kill":
		for _, a := range c.args[1:] {
			if a == "-1" || a == "0" || a == "--" {
				if a != "--" {
					return true
				}
			}
		}
	case prog == "pkill":
		// pkill by name can hit the user's own programs.
		return !hasFlag(c.args[1:], "P", "--parent")
	}
	return false
}

func chmodOutside(c command) bool {
	if !inSet(c.prog(), "chmod", "chown", "chgrp", "chattr", "setfacl") {
		return false
	}
	ops := operands(c.args[1:])
	if len(ops) < 2 {
		return false
	}
	recursive := hasFlag(c.args[1:], "R", "--recursive")
	for _, t := range ops[1:] {
		switch locate(c, t) {
		case outside:
			return true
		case whole, unknown:
			if recursive {
				return true
			}
		}
	}
	return false
}

// redirectOutside: > or >> to a file outside the work folder. /tmp and the
// usual devices are fine: logs and servers' output go there.
func redirectOutside(c command) bool {
	for _, t := range c.redirects {
		if inSet(t, "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty") || strings.HasPrefix(t, "&") {
			continue
		}
		if strings.HasPrefix(filepath.Clean(t), "/tmp/") || strings.HasPrefix(filepath.Clean(t), os.TempDir()+"/") {
			continue
		}
		if locate(c, t) == outside {
			return true
		}
	}
	if c.prog() == "tee" {
		for _, t := range operands(c.args[1:]) {
			if !strings.HasPrefix(filepath.Clean(t), "/tmp/") && locate(c, t) == outside {
				return true
			}
		}
	}
	return false
}

func publishes(c command) bool {
	ops := operands(c.args[1:])
	first := func(set ...string) bool { return len(ops) > 0 && inSet(ops[0], set...) }
	switch c.prog() {
	case "npm", "pnpm", "yarn", "bun":
		return first("publish", "unpublish", "deprecate")
	case "cargo":
		return first("publish", "yank")
	case "twine":
		return first("upload")
	case "gem":
		return first("push", "yank")
	case "gh":
		if len(ops) < 2 {
			return false
		}
		switch ops[0] {
		case "repo":
			return inSet(ops[1], "delete", "archive", "rename", "edit")
		case "release":
			return inSet(ops[1], "delete", "delete-asset")
		case "pr":
			return inSet(ops[1], "merge")
		case "secret", "variable":
			return inSet(ops[1], "delete", "remove")
		}
	case "docker", "podman":
		return first("push")
	}
	return false
}

func dockerPrune(c command) bool {
	if !inSet(c.prog(), "docker", "podman", "docker-compose") {
		return false
	}
	ops := operands(c.args[1:])
	if c.prog() == "docker-compose" || (len(ops) > 0 && ops[0] == "compose") {
		return hasFlag(c.args[1:], "v", "--volumes") && inSet("down", ops...)
	}
	if len(ops) < 1 {
		return false
	}
	switch ops[0] {
	case "system", "volume", "image", "container", "builder", "network", "buildx":
		return len(ops) > 1 && inSet(ops[1], "prune", "rm", "remove")
	case "rmi":
		return true
	case "rm":
		return hasFlag(c.args[1:], "v", "--volumes")
	}
	return false
}

// wrappers run the command that follows them; the rules look at that one.
var wrappers = map[string]bool{
	"env": true, "nohup": true, "time": true, "nice": true, "ionice": true, "command": true,
	"exec": true, "builtin": true, "stdbuf": true, "timeout": true, "xargs": true, "watch": true,
	"setsid": true, "unbuffer": true, "chronic": true, "flock": true,
}

// unwrap drops leading variable assignments and wrapper programs with their
// options, so "FOO=1 timeout 5 rm -rf /" is seen as "rm -rf /".
func unwrap(args []string) []string {
	for len(args) > 0 {
		a := args[0]
		if eq := strings.IndexByte(a, '='); eq > 0 && !strings.HasPrefix(a, "-") && isName(a[:eq]) {
			args = args[1:]
			continue
		}
		if !wrappers[filepath.Base(a)] {
			return args
		}
		prog := filepath.Base(a)
		args = args[1:]
		for len(args) > 0 {
			next := args[0]
			if strings.HasPrefix(next, "-") {
				args = args[1:]
				if inSet(prog, "timeout", "nice", "ionice", "stdbuf", "xargs", "watch", "flock") && !strings.Contains(next, "=") && len(next) == 2 && len(args) > 0 && inSet(next, "-n", "-s", "-k", "-c", "-i", "-o", "-e", "-I", "-L", "-P", "-d", "-w") {
					args = args[1:]
				}
				continue
			}
			if (prog == "timeout" || prog == "flock") && len(args) > 1 {
				// timeout DURATION cmd, flock FILE cmd
				args = args[1:]
			}
			break
		}
	}
	return args
}

func isName(s string) bool {
	for i, r := range s {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return s != ""
}

// parseLine splits a command line into simple commands, following cd to know
// each one's folder and looking into sh -c and eval strings.
func parseLine(line, root string) []command {
	return parseIn(line, root, root, 0)
}

func parseIn(line, root, cwd string, depth int) []command {
	var cmds []command
	for _, seg := range split(line) {
		c := command{args: unwrap(seg.words), redirects: seg.redirects, cwd: cwd, root: root}
		if len(c.args) == 0 {
			if len(c.redirects) > 0 {
				cmds = append(cmds, c)
			}
			continue
		}
		prog := c.prog()
		switch {
		case prog == "cd" || prog == "pushd":
			ops := operands(c.args[1:])
			switch {
			case len(ops) == 0:
				cwd = ""
				if home, err := os.UserHomeDir(); err == nil {
					cwd = home
				}
			case strings.ContainsAny(ops[0], "$`") || ops[0] == "-":
				cwd = ""
			case filepath.IsAbs(ops[0]):
				cwd = filepath.Clean(ops[0])
			case strings.HasPrefix(ops[0], "~"):
				cwd = ""
				if home, err := os.UserHomeDir(); err == nil {
					cwd = filepath.Join(home, strings.TrimPrefix(ops[0], "~"))
				}
			case cwd != "":
				cwd = filepath.Join(cwd, ops[0])
			}
			continue
		case depth < 3 && inSet(prog, "sh", "bash", "zsh", "dash", "ksh", "fish"):
			for i, a := range c.args[1:] {
				if strings.HasPrefix(a, "-") && strings.Contains(a, "c") && i+2 < len(c.args) {
					cmds = append(cmds, parseIn(c.args[i+2], root, cwd, depth+1)...)
					break
				}
			}
		case depth < 3 && prog == "eval":
			cmds = append(cmds, parseIn(strings.Join(c.args[1:], " "), root, cwd, depth+1)...)
		}
		cmds = append(cmds, c)
	}
	return cmds
}

type segment struct {
	words     []string
	redirects []string
}

// split is a small shell lexer: quotes, escapes, the operators that end a
// simple command (; & | && || newline, parentheses, $( and backticks) and
// the redirections. Text inside $( ) and backticks is split too, as commands
// of its own.
func split(line string) []segment {
	var (
		segs    []segment
		cur     segment
		word    strings.Builder
		inWord  bool
		quote   rune
		pending string // ">" or "<" when the next word is a redirected file
	)
	endWord := func() {
		if !inWord {
			return
		}
		w := word.String()
		word.Reset()
		inWord = false
		switch pending {
		case ">":
			cur.redirects = append(cur.redirects, w)
			pending = ""
			return
		case "<":
			// An input file is only read.
			pending = ""
			return
		}
		cur.words = append(cur.words, w)
	}
	endSeg := func() {
		endWord()
		pending = ""
		if len(cur.words) > 0 || len(cur.redirects) > 0 {
			segs = append(segs, cur)
		}
		cur = segment{}
	}
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case quote == '"':
			switch {
			case r == '"':
				quote = 0
			case r == '\\' && i+1 < len(runes) && strings.ContainsRune(`"\$`+"`", runes[i+1]):
				i++
				word.WriteRune(runes[i])
			default:
				word.WriteRune(r)
			}
		case r == '\\':
			if i+1 < len(runes) {
				i++
				if runes[i] != '\n' {
					word.WriteRune(runes[i])
					inWord = true
				}
			}
		case r == '\'' || r == '"':
			quote = r
			inWord = true
		case r == ' ' || r == '\t':
			endWord()
		case r == '\n' || r == ';' || r == '&' || r == '|' || r == '(' || r == ')' || r == '`' || isBrace(runes, i, inWord):
			if r == '&' && i+1 < len(runes) && runes[i+1] == '>' {
				endWord()
				pending = ">"
				i++
				if i+1 < len(runes) && runes[i+1] == '>' {
					i++
				}
				continue
			}
			if r == '&' && i > 0 && runes[i-1] == '>' {
				continue
			}
			endSeg()
		case r == '$' && i+1 < len(runes) && runes[i+1] == '(':
			endSeg()
			i++
		case r == '>' || r == '<':
			// 2> and 2>&1: a word of digits right before is a descriptor.
			if inWord && isDigits(word.String()) {
				word.Reset()
				inWord = false
			} else {
				endWord()
			}
			if i+1 < len(runes) && runes[i+1] == '>' {
				i++
			}
			if i+1 < len(runes) && runes[i+1] == '&' {
				// >&2: duplication, no file.
				i++
				for i+1 < len(runes) && (runes[i+1] >= '0' && runes[i+1] <= '9' || runes[i+1] == '-') {
					i++
				}
				continue
			}
			if r == '>' {
				pending = ">"
			} else {
				pending = "<"
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	endSeg()
	return segs
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// isBrace reports a { or } that groups commands, as in "{ a; b; }", and not
// one of a brace expansion, as in "rm {a,b}".
func isBrace(runes []rune, i int, inWord bool) bool {
	if inWord || (runes[i] != '{' && runes[i] != '}') {
		return false
	}
	if runes[i] == '{' {
		return i+1 < len(runes) && (runes[i+1] == ' ' || runes[i+1] == '\t' || runes[i+1] == '\n')
	}
	return i+1 == len(runes) || strings.ContainsRune(" \t\n;&|)", runes[i+1])
}
