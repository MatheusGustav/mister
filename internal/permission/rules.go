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
	// deep is a shell or eval nested deeper than the parser opens.
	deep bool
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
			Name:   "comando montado pelo shell",
			Reason: "o nome do programa só aparece quando o shell roda, e a regra não sabe o que ele faz",
			cmd:    builtName,
		},
		{
			Name:   "comandos que a regra não vê",
			Reason: "o shell vai ler comandos da entrada ou de camadas demais, e a regra não consegue olhar o que eles fazem",
			cmd:    func(c command) bool { return c.deep || shellReadsInput(c) },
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
			Reason: "sobrescreve, move ou edita arquivos fora da pasta de trabalho",
			cmd:    func(c command) bool { return redirectOutside(c) || changeOutside(c) },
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

// builtName: the program's name comes from a variable, a substitution, a
// glob or braces, as in $x, /bin/r? or {rm,-rf,~}.
func builtName(c command) bool {
	if len(c.args) == 0 {
		return false
	}
	name := c.args[0]
	if strings.ContainsAny(name, "$`*?") || (strings.Contains(name, "[") && name != "[" && name != "[[") {
		return true
	}
	if strings.Contains(name, "{") {
		words, ok := braces(name)
		return !ok || len(words) > 1
	}
	return false
}

// shellReadsInput: a shell with no -c and no script reads its commands from
// the input, as in "echo 'rm -rf ~' | bash" or bash <<< "...".
func shellReadsInput(c command) bool {
	if !inSet(c.prog(), shells...) {
		return false
	}
	args := c.args[1:]
	if hasFlag(args, "", "--version", "--help") {
		return false
	}
	_, hasC, ok := shellString(args)
	if hasC {
		return false
	}
	return !ok || readsStdin(args)
}

// readsStdin: -s makes a shell read the input even with arguments.
func readsStdin(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--" || a == "-" || !(strings.HasPrefix(a, "-") || strings.HasPrefix(a, "+")):
			return false
		case inSet(a, "--rcfile", "--init-file", "-o", "+o", "-O", "+O"):
			i++
		case strings.HasPrefix(a, "--"):
		case a[0] == '-' && strings.Contains(a[1:], "s"):
			return true
		}
	}
	return false
}

var shells = []string{"sh", "bash", "zsh", "dash", "ksh", "fish"}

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
	if strings.Contains(target, "{") {
		words, ok := braces(target)
		if !ok {
			return unknown
		}
		if len(words) > 1 || words[0] != target {
			worst := inside
			for _, w := range words {
				if l := locate(c, w); rank(l) > rank(worst) {
					worst = l
				}
			}
			return worst
		}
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

// rank orders the places from the safest: a path outside is worse than one
// only the shell knows, which is worse than the whole folder.
func rank(w where) int {
	switch w {
	case whole:
		return 1
	case unknown:
		return 2
	case outside:
		return 3
	}
	return 0
}

// braceLimit caps how many words a brace expansion may make.
const braceLimit = 64

// braces expands {a,b} in a word the way the shell does, and puts the start
// of a {x..y} range in its place: the range only changes a name, never the
// folder. ok is false when the expansion passes braceLimit words.
func braces(word string) (words []string, ok bool) {
	words = []string{word}
	for i := 0; i < len(words); {
		w := words[i]
		open, end, parts := braceGroup(w)
		if open < 0 {
			i++
			continue
		}
		expanded := make([]string, 0, len(parts))
		for _, p := range parts {
			expanded = append(expanded, w[:open]+p+w[end+1:])
		}
		words = append(words[:i], append(expanded, words[i+1:]...)...)
		if len(words) > braceLimit {
			return nil, false
		}
	}
	return words, true
}

// braceGroup finds the first {...} of w the shell expands: with a comma at
// its own level, or a range. It returns where it opens and closes and what
// it turns into; open is -1 when there is none.
func braceGroup(w string) (open, end int, parts []string) {
	for open = strings.IndexByte(w, '{'); open >= 0; {
		depth, last := 0, open+1
		parts = nil
		for i := open; i < len(w); i++ {
			switch w[i] {
			case '{':
				depth++
			case ',':
				if depth == 1 {
					parts = append(parts, w[last:i])
					last = i + 1
				}
			case '}':
				depth--
				if depth > 0 {
					continue
				}
				inner := w[open+1 : i]
				if parts != nil {
					return open, i, append(parts, w[last:i])
				}
				if from, _, isRange := strings.Cut(inner, ".."); isRange && from != "" && !strings.ContainsAny(inner, "{}/") {
					return open, i, []string{from}
				}
				i = len(w)
			}
		}
		next := strings.IndexByte(w[open+1:], '{')
		if next < 0 {
			break
		}
		open += next + 1
	}
	return -1, -1, nil
}

// rmOutside: rm that reaches outside the work folder or a path only the
// shell knows, or a recursive rm of the whole folder.
func rmOutside(c command) bool {
	if c.prog() != "rm" {
		return false
	}
	recursive := hasFlag(c.args[1:], "rR", "--recursive")
	for _, t := range operands(c.args[1:]) {
		switch locate(c, t) {
		case outside, unknown:
			return true
		case whole:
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
		return hasFlag(args, "fB", "--force", "--pathspec-from-file") || checkoutPaths(c, args)
	case "switch":
		return hasFlag(args, "fC", "--force", "--discard-changes", "--force-create")
	case "restore":
		staged := hasFlag(args, "S", "--staged")
		worktree := hasFlag(args, "W", "--worktree")
		return !staged || worktree
	case "stash":
		ops := operands(args)
		return len(ops) > 0 && inSet(ops[0], "drop", "clear")
	case "branch":
		return hasFlag(args, "DMCf", "--force")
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

// checkoutPaths: git checkout given files, which overwrites their uncommitted
// changes. One name alone is a branch, unless it is a file that exists.
func checkoutPaths(c command, args []string) bool {
	var ops []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return i+1 < len(args)
		case inSet(a, "-b", "-B", "--orphan"):
			i++
		case strings.HasPrefix(a, "-") && a != "-":
		default:
			ops = append(ops, a)
		}
	}
	if len(ops) != 1 {
		return len(ops) > 1
	}
	p := ops[0]
	if p == "." || strings.ContainsAny(p, "*?[$`") {
		return true
	}
	if !filepath.IsAbs(p) {
		if c.cwd == "" {
			return false
		}
		p = filepath.Join(c.cwd, p)
	}
	_, err := os.Stat(p)
	return err == nil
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
	prog := c.prog()
	if !inSet(prog, "chmod", "chown", "chgrp", "chattr", "setfacl") {
		return false
	}
	recursive := hasFlag(c.args[1:], "R", "--recursive")
	for _, t := range permTargets(prog, c.args[1:]) {
		switch locate(c, t) {
		case outside, unknown:
			return true
		case whole:
			if recursive {
				return true
			}
		}
	}
	return false
}

// permTargets are the files chmod and its kin change: what follows the mode,
// the owner or the ACL. A mode like -x looks like a flag, but is the mode.
func permTargets(prog string, args []string) []string {
	var ops []string
	ended := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case ended || a == "-" || !strings.HasPrefix(a, "-"):
			ops = append(ops, a)
		case a == "--":
			ended = true
		case prog == "chmod" && onlyOf(a[1:], "rwxXstugo=+-,01234567"),
			prog == "chattr" && onlyOf(a[1:], "aAcCdDeFijmPsStTux"):
			ops = append(ops, a)
		case prog == "chattr" && inSet(a, "-v", "-p"),
			prog == "setfacl" && inSet(a, "-m", "-M", "-x", "-X", "--modify", "--modify-file", "--remove", "--remove-file", "--set", "--set-file"):
			i++
		}
	}
	if prog == "setfacl" {
		return ops
	}
	if len(ops) < 2 {
		return nil
	}
	return ops[1:]
}

func onlyOf(s, set string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune(set, r) {
			return false
		}
	}
	return true
}

// redirectOutside: > or >> to a file outside the work folder, or to a path
// only the shell knows. The usual devices are fine.
func redirectOutside(c command) bool {
	for _, t := range c.redirects {
		if inSet(t, "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty") || strings.HasPrefix(t, "&") {
			continue
		}
		if writesOutside(c, t) {
			return true
		}
	}
	if c.prog() == "tee" {
		for _, t := range operands(c.args[1:]) {
			if writesOutside(c, t) {
				return true
			}
		}
	}
	return false
}

// writesOutside: changing t touches something outside the work folder, or a
// path only the shell knows. /tmp is fine: logs and servers' output go there.
// Braces are expanded first, so /tmp/{x,../etc/hosts} does not pass as /tmp.
func writesOutside(c command, t string) bool {
	if strings.ContainsAny(t, "$`") {
		return true
	}
	words, ok := braces(t)
	if !ok {
		return true
	}
	for _, w := range words {
		if inTmp(c, w) {
			continue
		}
		if l := locate(c, w); l == outside || l == unknown {
			return true
		}
	}
	return false
}

func inTmp(c command, path string) bool {
	if !filepath.IsAbs(path) {
		if c.cwd == "" {
			return false
		}
		path = filepath.Join(c.cwd, path)
	}
	clean := filepath.Clean(path)
	for _, tmp := range []string{"/tmp", filepath.Clean(os.TempDir())} {
		if clean == tmp || strings.HasPrefix(clean, tmp+"/") {
			return true
		}
	}
	return false
}

// changeOutside: copying over, moving or editing files outside the work
// folder: the destination of cp, install and ln; every file of mv, truncate
// and sed -i; the destination of rsync with --delete.
func changeOutside(c command) bool {
	args := c.args[1:]
	anyOutside := func(files []string) bool {
		for _, f := range files {
			if writesOutside(c, f) {
				return true
			}
		}
		return false
	}
	switch c.prog() {
	case "cp", "install", "ln":
		if dir, ok := optionArg(args, "-t", "--target-directory"); ok {
			return writesOutside(c, dir)
		}
		ops := operandsWithout(args, true, "-t", "--target-directory", "-S", "--suffix", "-m", "--mode", "-o", "--owner", "-g", "--group")
		return len(ops) > 1 && writesOutside(c, ops[len(ops)-1])
	case "mv":
		files := operandsWithout(args, true, "-t", "--target-directory", "-S", "--suffix")
		if dir, ok := optionArg(args, "-t", "--target-directory"); ok {
			files = append(files, dir)
		}
		return anyOutside(files)
	case "truncate":
		return anyOutside(operandsWithout(args, true, "-s", "--size", "-r", "--reference"))
	case "sed":
		if !sedInPlace(args) {
			return false
		}
		files := operandsWithout(args, true, "-e", "--expression", "-f", "--file", "-l", "--line-length")
		if _, ok := optionArg(args, "-e", "--expression", "-f", "--file"); !ok && len(files) > 0 {
			files = files[1:]
		}
		return anyOutside(files)
	case "rsync":
		moves := false
		for _, a := range args {
			moves = moves || a == "--remove-source-files"
		}
		// rsync takes no abbreviated options: --partial is not --partial-dir.
		ops := operandsWithout(args, false, rsyncValues...)
		if len(ops) < 2 {
			return false
		}
		dest := ops[len(ops)-1]
		if remote(dest) || writesOutside(c, dest) {
			return true
		}
		return moves && anyOutside(ops[:len(ops)-1])
	}
	return false
}

var rsyncValues = []string{"-e", "--rsh", "-f", "--filter", "--exclude", "--include", "--exclude-from", "--include-from",
	"--files-from", "--log-file", "--rsync-path", "-T", "--temp-dir", "--backup-dir", "--partial-dir", "--chmod", "--chown",
	"-B", "--block-size", "--bwlimit", "--timeout", "--port", "--password-file", "--compare-dest", "--copy-dest",
	"--link-dest", "--max-size", "--min-size", "--out-format", "--suffix", "--info", "--debug"}

// remote says an rsync path is on another machine: host:path or rsync://.
func remote(path string) bool {
	if strings.HasPrefix(path, "rsync://") {
		return true
	}
	colon := strings.IndexByte(path, ':')
	return colon > 0 && !strings.Contains(path[:colon], "/")
}

// sedInPlace says sed edits the files themselves: -i, -i.bak, -Ei or
// --in-place.
func sedInPlace(args []string) bool {
	for _, a := range args {
		switch {
		case a == "--":
			return false
		case strings.HasPrefix(a, "--"):
			if name, _, _ := strings.Cut(a, "="); isOption(name, true, "--in-place") {
				return true
			}
		case strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--"):
			letters, _, _ := strings.Cut(a[1:], ".")
			if strings.ContainsRune(letters, 'i') {
				return true
			}
		}
	}
	return false
}

// optionArg returns the value of the first of the options given, written
// apart (-t dir), together (-tdir, --target-directory=dir) or at the end of
// a group of short options (-rt dir).
func optionArg(args []string, names ...string) (string, bool) {
	for i, a := range args {
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		value, joined, ok := valueOf(a, true, names)
		if !ok {
			continue
		}
		if joined {
			return value, true
		}
		if i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

// operandsWithout are the operands, skipping the word after each option of
// valued that takes it apart. gnu takes a long option by any start of its
// name, as GNU tools do.
func operandsWithout(args []string, gnu bool, valued ...string) []string {
	var out []string
	ended := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case ended || a == "-" || !strings.HasPrefix(a, "-"):
			out = append(out, a)
		case a == "--":
			ended = true
		default:
			if _, joined, ok := valueOf(a, gnu, valued); ok && !joined {
				i++
			}
		}
	}
	return out
}

// valueOf looks for one of names in an option word: --name, --name=value,
// -Xvalue, or a short option inside a group (-rt). ok says it is there;
// joined says its value came in the same word.
func valueOf(a string, gnu bool, names []string) (value string, joined, ok bool) {
	if strings.HasPrefix(a, "--") {
		name, v, has := strings.Cut(a, "=")
		return v, has, isOption(name, gnu, names...)
	}
	for j := 1; j < len(a); j++ {
		if inSet("-"+a[j:j+1], names...) {
			return a[j+1:], j+1 < len(a), true
		}
	}
	return "", false, false
}

// isOption says the long option word opt is one of names. With gnu, a start
// of the name is enough: --targ is --target-directory.
func isOption(opt string, gnu bool, names ...string) bool {
	for _, n := range names {
		if opt == n || (gnu && len(opt) > 2 && strings.HasPrefix(n, opt)) {
			return true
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

// keywords open a command of their own: "then rm -rf ~" runs rm.
var keywords = map[string]bool{
	"if": true, "then": true, "elif": true, "else": true, "do": true,
	"while": true, "until": true, "!": true, "coproc": true,
}

// wrapperValues are the wrapper options that take the next word as value.
var wrapperValues = map[string][]string{
	"env":     {"-u", "--unset", "-C", "--chdir", "-S", "--split-string"},
	"exec":    {"-a"},
	"time":    {"-f", "--format", "-o", "--output"},
	"nice":    {"-n", "--adjustment"},
	"ionice":  {"-c", "--class", "-n", "--classdata", "-p", "--pid", "-P", "--pgid", "-u", "--uid"},
	"stdbuf":  {"-i", "--input", "-o", "--output", "-e", "--error"},
	"timeout": {"-k", "--kill-after", "-s", "--signal"},
	"xargs":   {"-a", "--arg-file", "-E", "-I", "-L", "-d", "--delimiter", "-n", "--max-args", "-P", "--max-procs", "-s", "--max-chars", "--process-slot-var"},
	"watch":   {"-n", "--interval", "-q", "--equexit"},
	"flock":   {"-w", "--wait", "--timeout", "-E", "--conflict-exit-code", "-c", "--command"},
}

// fromStdin stands for the words xargs adds from its input: only the run
// knows them, so the rules take them as a path only the shell knows.
const fromStdin = "$(xargs)"

// unwrap drops leading variable assignments and wrapper programs with their
// options, so "FOO=1 timeout 5 rm -rf /" is seen as "rm -rf /". It also
// returns the folder the command runs in, which env -C changes.
func unwrap(args []string, cwd string) ([]string, string) {
	stdin := false
	for len(args) > 0 {
		a := args[0]
		if keywords[a] {
			args = args[1:]
			continue
		}
		if eq := strings.IndexByte(a, '='); eq > 0 && !strings.HasPrefix(a, "-") && isName(a[:eq]) {
			args = args[1:]
			continue
		}
		prog := filepath.Base(a)
		if !wrappers[prog] {
			if stdin {
				args = append(args[:len(args):len(args)], fromStdin)
			}
			return args, cwd
		}
		stdin = stdin || prog == "xargs"
		args = args[1:]
		direct := false
		for len(args) > 0 && strings.HasPrefix(args[0], "-") {
			opt, value, joined := optionValue(args[0])
			args = args[1:]
			if prog == "watch" && inSet(opt, "-x", "--exec") {
				direct = true
			}
			if !joined && inSet(opt, wrapperValues[prog]...) && len(args) > 0 {
				value, args = args[0], args[1:]
			}
			switch {
			case prog == "env" && inSet(opt, "-C", "--chdir"):
				cwd = moveTo(cwd, value)
			case prog == "env" && inSet(opt, "-S", "--split-string"):
				args = append(strings.Fields(value), args...)
			case prog == "flock" && inSet(opt, "-c", "--command"):
				return []string{"sh", "-c", value}, cwd
			}
		}
		if prog == "watch" && !direct && len(args) > 0 {
			// watch hands its words to sh -c.
			return []string{"sh", "-c", strings.Join(args, " ")}, cwd
		}
		if (prog == "timeout" || prog == "flock") && len(args) > 1 {
			// timeout DURATION cmd, flock FILE cmd
			args = args[1:]
			if prog == "flock" && inSet(args[0], "-c", "--command") && len(args) > 1 {
				return []string{"sh", "-c", args[1]}, cwd
			}
		}
	}
	return args, cwd
}

// optionValue splits --name=value and -Xvalue; joined says the value came in
// the same word.
func optionValue(a string) (opt, value string, joined bool) {
	if strings.HasPrefix(a, "--") {
		name, v, ok := strings.Cut(a, "=")
		return name, v, ok
	}
	if len(a) > 2 {
		return a[:2], a[2:], true
	}
	return a, "", false
}

// moveTo is the folder after cd target, from cwd; "" when only the shell
// knows it.
func moveTo(cwd, target string) string {
	switch {
	case strings.ContainsAny(target, "$`") || target == "-":
		return ""
	case filepath.IsAbs(target):
		return filepath.Clean(target)
	case strings.HasPrefix(target, "~"):
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(target, "~"))
		}
		return ""
	case cwd != "":
		return filepath.Join(cwd, target)
	}
	return ""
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

// maxDepth is how many sh -c and eval inside each other the parser opens.
const maxDepth = 3

func parseIn(line, root, cwd string, depth int) []command {
	var cmds []command
	for _, seg := range split(line) {
		args, at := unwrap(seg.words, cwd)
		c := command{args: args, redirects: seg.redirects, cwd: at, root: root}
		if len(c.args) == 0 {
			if len(c.redirects) > 0 {
				cmds = append(cmds, c)
			}
			continue
		}
		prog := c.prog()
		switch {
		case prog == "cd" || prog == "pushd":
			if len(c.redirects) > 0 {
				// The redirect opens in the folder before the cd.
				cmds = append(cmds, c)
			}
			ops := operands(c.args[1:])
			switch {
			case len(ops) == 0:
				cwd = moveTo(cwd, "~")
			default:
				cwd = moveTo(cwd, ops[0])
			}
			continue
		case inSet(prog, shells...):
			if s, hasC, ok := shellString(c.args[1:]); ok && hasC {
				if depth < maxDepth {
					cmds = append(cmds, parseIn(s, root, c.cwd, depth+1)...)
				} else {
					c.deep = true
				}
			}
		case prog == "eval":
			if depth < maxDepth {
				cmds = append(cmds, parseIn(strings.Join(c.args[1:], " "), root, c.cwd, depth+1)...)
			} else {
				c.deep = true
			}
		}
		cmds = append(cmds, c)
	}
	return cmds
}

// shellString finds the first word of a shell's arguments that is not an
// option: the command string when a short option group has the c (hasC),
// the script otherwise. found is false when there is no such word.
func shellString(args []string) (word string, hasC, found bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--" || a == "-":
			if i+1 < len(args) {
				return args[i+1], hasC, true
			}
			return "", hasC, false
		case strings.HasPrefix(a, "--command="):
			return strings.TrimPrefix(a, "--command="), true, true
		case a == "--command":
			if i+1 < len(args) {
				return args[i+1], true, true
			}
			return "", true, false
		case inSet(a, "--rcfile", "--init-file", "-o", "+o", "-O", "+O"):
			i++
		case strings.HasPrefix(a, "--"):
		case strings.HasPrefix(a, "-") || strings.HasPrefix(a, "+"):
			if a[0] == '-' && strings.Contains(a[1:], "c") {
				hasC = true
			}
		default:
			return a, hasC, true
		}
	}
	return "", hasC, false
}

type segment struct {
	words     []string
	redirects []string
}

// split is a small shell lexer: quotes, escapes, the operators that end a
// simple command (; & | && || newline, parentheses) and the redirections.
// Text inside $( ) and backticks, quoted with " or not, is split too, as
// commands of its own that come before the one around it; that one keeps
// the text in its word, so the word counts as known only to the shell.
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
	subst := func(i int) int {
		inner := i + 1
		end := 0
		if runes[i] == '$' {
			inner++
			end = closeParen(runes, inner)
		} else {
			end = closeTick(runes, inner)
		}
		segs = append(segs, split(string(runes[inner:min(end, len(runes))]))...)
		stop := min(end+1, len(runes))
		word.WriteString(string(runes[i:stop]))
		inWord = true
		return stop - 1
	}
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
			case isSubst(runes, i):
				i = subst(i)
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
		case isSubst(runes, i):
			i = subst(i)
		case r == '\n' || r == ';' || r == '&' || r == '|' || r == '(' || r == ')' || isBrace(runes, i, inWord):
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
			if r == '>' && i+1 < len(runes) && runes[i+1] == '|' {
				i++
			}
			if i+1 < len(runes) && runes[i+1] == '&' {
				i++
				if i+1 < len(runes) && (isDigits(string(runes[i+1])) || runes[i+1] == '-') {
					// >&2: duplication, no file. >&file writes the file.
					for i+1 < len(runes) && (isDigits(string(runes[i+1])) || runes[i+1] == '-') {
						i++
					}
					continue
				}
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

func isSubst(runes []rune, i int) bool {
	return runes[i] == '`' || (runes[i] == '$' && i+1 < len(runes) && runes[i+1] == '(')
}

// closeParen is the index of the ) that closes a $( whose text starts at i,
// or len(runes) when there is none.
func closeParen(runes []rune, i int) int {
	depth := 1
	var quote rune
	for ; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\\' && quote != '\'':
			i++
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '(':
			depth++
		case r == ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(runes)
}

// closeTick is the index of the backtick that closes one whose text starts
// at i, or len(runes) when there is none.
func closeTick(runes []rune, i int) int {
	for ; i < len(runes); i++ {
		switch runes[i] {
		case '\\':
			i++
		case '`':
			return i
		}
	}
	return len(runes)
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
