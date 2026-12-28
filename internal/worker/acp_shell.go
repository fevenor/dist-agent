package worker

import (
	"path/filepath"
	"regexp"
	"strings"
)

type shellEnvVar struct {
	Key   string
	Value string
}

type shellSegment struct {
	Op   string // 前驱操作符："" | "&&" | "||" | "|" | ";" | "\n"
	Env  []shellEnvVar
	Args []string
}

var (
	acpSafeReadOnlyEnvKeys = map[string]bool{
		"GIT_PAGER":              true,
		"GIT_OPTIONAL_LOCKS":     true,
		"GIT_NO_REPLACE_OBJECTS": true,
		"PAGER":                  true,
		"LC_ALL":                 true,
		"LC_CTYPE":               true,
		"LC_COLLATE":             true,
		"LANG":                   true,
		"LANGUAGE":               true,
		"NO_COLOR":               true,
		"CLICOLOR":               true,
		"CLICOLOR_FORCE":         true,
		"FORCE_COLOR":            true,
		"TERM":                   true,
		"COLUMNS":                true,
		"LINES":                  true,
		"TZ":                     true,
	}

	acpPureReadOnlyCommands = map[string]bool{
		"ls": true, "dir": true, "vdir": true, "cat": true, "tac": true, "head": true,
		"wc": true, "stat": true, "file": true, "rg": true, "grep": true, "egrep": true,
		"fgrep": true, "ag": true, "ack": true, "fd": true, "fdfind": true, "tree": true,
		"which": true, "type": true, "whereis": true, "dirname": true, "basename": true,
		"realpath": true, "readlink": true, "nl": true, "cut": true, "tr": true, "uniq": true,
		"diff": true, "cmp": true, "comm": true, "fold": true, "fmt": true, "column": true,
		"expand": true, "unexpand": true, "paste": true, "join": true, "rev": true,
		"strings": true, "hexdump": true, "od": true, "xxd": true,
		"sha256sum": true, "sha1sum": true, "sha512sum": true, "md5sum": true,
		"cksum": true, "b2sum": true, "du": true, "df": true, "uname": true, "date": true,
		"id": true, "whoami": true, "hostname": true, "nproc": true, "ps": true, "pgrep": true,
		"ss": true, "lsof": true, "jq": true, "bat": true, "batcat": true,
		"seq": true, "expr": true, "bc": true,
	}

	acpReadOnlyBuiltins = map[string]bool{
		"pwd": true, "echo": true, "printf": true, "true": true, "false": true,
		":": true, "test": true, "[": true,
	}

	acpGitReadOnlySubcommands = map[string]bool{
		"status": true, "diff": true, "diff-tree": true, "diff-files": true, "diff-index": true,
		"log": true, "shortlog": true, "whatchanged": true, "show": true, "show-ref": true,
		"for-each-ref": true, "rev-parse": true, "rev-list": true, "merge-base": true,
		"name-rev": true, "cherry": true, "ls-files": true, "ls-tree": true, "ls-remote": true,
		"describe": true, "cat-file": true, "blame": true, "annotate": true, "grep": true,
		"check-ignore": true, "check-attr": true, "count-objects": true, "symbolic-ref": true,
		"verify-commit": true, "verify-tag": true, "fsck": true, "version": true, "help": true,
		"--version": true, "--help": true,
	}

	acpGitNoShortOutputSubcommands = map[string]bool{
		"diff": true, "diff-tree": true, "diff-files": true, "diff-index": true,
		"log": true, "show": true,
	}

	acpVersionOnlyCommands = map[string]bool{
		"python": true, "python3": true, "node": true, "uv": true, "pnpm": true,
		"npm": true, "npx": true, "rustc": true, "cargo": true, "tsc": true,
		"eslint": true, "pytest": true, "vitest": true,
	}

	acpDangerousAwkRe = regexp.MustCompile(`(?i)\b(?:system|getline)\b`)
	acpEnvKeyRe       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func extractShellCommand(rawInput map[string]any) string {
	if len(rawInput) == 0 {
		return ""
	}
	for _, key := range []string{"command", "cmd", "CommandLine", "command_line", "commandLine"} {
		if v, ok := rawInput[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func skipInlineSpaces(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

// readSimpleWord 从 s[i:] 读取一个词（用于重定向目标等），处理单双引号与反斜杠转义。
func readSimpleWord(s string, i int) (word string, next int, ok bool) {
	i = skipInlineSpaces(s, i)
	if i >= len(s) {
		return "", i, false
	}
	var b strings.Builder
	started := false
	for i < len(s) {
		ch := s[i]
		switch ch {
		case ' ', '\t', '\r', '\n', '|', '&', ';', '<', '>', '(', ')':
			if !started {
				return "", i, false
			}
			return b.String(), i, true
		case '\'':
			started = true
			i++
			closed := false
			for i < len(s) {
				if s[i] == '\'' {
					i++
					closed = true
					break
				}
				b.WriteByte(s[i])
				i++
			}
			if !closed {
				return "", i, false
			}
		case '"':
			started = true
			i++
			closed := false
			for i < len(s) {
				c := s[i]
				if c == '"' {
					i++
					closed = true
					break
				}
				if c == '`' || (c == '$' && i+1 < len(s) && s[i+1] == '(') {
					return "", i, false
				}
				if c == '\\' && i+1 < len(s) {
					nxt := s[i+1]
					if nxt == '\n' {
						i += 2
						continue
					}
					if nxt == '$' || nxt == '`' || nxt == '"' || nxt == '\\' {
						b.WriteByte(nxt)
						i += 2
						continue
					}
				}
				b.WriteByte(c)
				i++
			}
			if !closed {
				return "", i, false
			}
		case '\\':
			started = true
			if i+1 < len(s) {
				if s[i+1] == '\n' {
					i += 2
					continue
				}
				b.WriteByte(s[i+1])
				i += 2
				continue
			}
			return "", i, false
		case '`':
			return "", i, false
		case '$':
			if i+1 < len(s) && s[i+1] == '(' {
				return "", i, false
			}
			started = true
			b.WriteByte(ch)
			i++
		default:
			started = true
			b.WriteByte(ch)
			i++
		}
	}
	if !started {
		return "", i, false
	}
	return b.String(), i, true
}

// parseShellPipeline 实现引号感知的 POSIX 子集词法与管道分段解析器。
// 放行无文件写入副作用的重定向（2>&1、1>&2、2>/dev/null、>/dev/null、1>/dev/null、&>/dev/null 与纯只读 stdin `< file`）；
// 严拒命令替换、进程替换、子 shell、代码块、后台 `&`、heredoc、输出写重定向与未闭合引号。
func parseShellPipeline(cmd string) ([]shellSegment, bool) {
	if cmd == "" || strings.Contains(cmd, "\x00") {
		return nil, false
	}
	type rawToken struct {
		val    string
		quoted bool
	}
	var segments []shellSegment
	var curTokens []rawToken
	pendingOp := ""
	needRightOperand := false

	flushSegment := func(nextOp string) bool {
		if len(curTokens) == 0 {
			if needRightOperand {
				return false
			}
			// 连续 `;` / 换行允许跳过空段；若 nextOp 是二元操作符（|、&&、||）则缺左操作数。
			if nextOp == "|" || nextOp == "&&" || nextOp == "||" {
				return false
			}
			return true
		}
		var seg shellSegment
		seg.Op = pendingOp
		inEnv := true
		for _, tok := range curTokens {
			if inEnv && !tok.quoted {
				if eq := strings.IndexByte(tok.val, '='); eq > 0 && acpEnvKeyRe.MatchString(tok.val[:eq]) {
					seg.Env = append(seg.Env, shellEnvVar{Key: tok.val[:eq], Value: tok.val[eq+1:]})
					continue
				}
				inEnv = false
			}
			seg.Args = append(seg.Args, tok.val)
		}
		segments = append(segments, seg)
		curTokens = nil
		pendingOp = nextOp
		needRightOperand = nextOp == "|" || nextOp == "&&" || nextOp == "||"
		return true
	}

	i := 0
	n := len(cmd)
	var buf strings.Builder
	inWord := false
	wordQuoted := false
	pushWord := func() {
		if inWord {
			curTokens = append(curTokens, rawToken{val: buf.String(), quoted: wordQuoted})
			buf.Reset()
			inWord = false
			wordQuoted = false
		}
	}

	for i < n {
		ch := cmd[i]
		// 空白：结束当前词。
		if ch == ' ' || ch == '\t' {
			pushWord()
			i++
			continue
		}
		// 行尾注释：仅未引用且处于词首时生效。
		if ch == '#' && !inWord {
			for i < n && cmd[i] != '\n' {
				i++
			}
			continue
		}
		// 换行切分语句。
		if ch == '\r' || ch == '\n' {
			pushWord()
			if ch == '\r' && i+1 < n && cmd[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			if !flushSegment("\n") {
				return nil, false
			}
			continue
		}
		// 分号切分语句。
		if ch == ';' {
			pushWord()
			i++
			if !flushSegment(";") {
				return nil, false
			}
			continue
		}
		// 管道与逻辑或。
		if ch == '|' {
			pushWord()
			op := "|"
			if i+1 < n && cmd[i+1] == '|' {
				op = "||"
				i += 2
			} else {
				i++
			}
			if !flushSegment(op) {
				return nil, false
			}
			continue
		}
		// 逻辑与、&>/dev/null 或危险的裸后台 `&`。
		if ch == '&' {
			if i+1 < n && cmd[i+1] == '&' {
				pushWord()
				i += 2
				if !flushSegment("&&") {
					return nil, false
				}
				continue
			}
			if i+1 < n && cmd[i+1] == '>' {
				// 仅放行 &>/dev/null（拒绝 &>> 与其它目标）。
				if i+2 < n && cmd[i+2] == '>' {
					return nil, false
				}
				pushWord()
				target, next, ok := readSimpleWord(cmd, i+2)
				if !ok || target != "/dev/null" {
					return nil, false
				}
				i = next
				continue
			}
			return nil, false
		}
		// 子 shell 与进程替换一律拒绝。
		if ch == '(' || ch == ')' || ch == '`' {
			return nil, false
		}
		// 命令替换拒绝。
		if ch == '$' && i+1 < n && cmd[i+1] == '(' {
			return nil, false
		}
		// 输入重定向与 heredoc / 进程替换。
		if ch == '<' {
			if i+1 < n && (cmd[i+1] == '<' || cmd[i+1] == '(' || cmd[i+1] == '>') {
				return nil, false
			}
			// 剥离带纯数字 fd 前缀的 `<`（如 `0< file`）。
			if inWord && !wordQuoted && isAllDigits(buf.String()) {
				if buf.String() != "0" {
					return nil, false
				}
				buf.Reset()
				inWord = false
			} else {
				pushWord()
			}
			_, next, ok := readSimpleWord(cmd, i+1)
			if !ok {
				return nil, false
			}
			i = next
			continue
		}
		// 输出重定向：仅放行 2>&1、1>&2、2>/dev/null、1>/dev/null、>/dev/null。
		if ch == '>' {
			if i+1 < n && (cmd[i+1] == '>' || cmd[i+1] == '|' || cmd[i+1] == '(') {
				return nil, false
			}
			fd := ""
			if inWord && !wordQuoted && isAllDigits(buf.String()) {
				fd = buf.String()
				buf.Reset()
				inWord = false
			} else {
				pushWord()
			}
			if i+1 < n && cmd[i+1] == '&' {
				target, next, ok := readSimpleWord(cmd, i+2)
				if !ok {
					return nil, false
				}
				if (fd == "2" && target == "1") || (fd == "1" && target == "2") {
					i = next
					continue
				}
				return nil, false
			}
			if fd != "" && fd != "1" && fd != "2" {
				return nil, false
			}
			target, next, ok := readSimpleWord(cmd, i+1)
			if !ok || target != "/dev/null" {
				return nil, false
			}
			i = next
			continue
		}
		// 单引号：内部全部按字面量。
		if ch == '\'' {
			inWord = true
			wordQuoted = true
			i++
			closed := false
			for i < n {
				if cmd[i] == '\'' {
					i++
					closed = true
					break
				}
				buf.WriteByte(cmd[i])
				i++
			}
			if !closed {
				return nil, false
			}
			continue
		}
		// 双引号：处理转义，严拒未转义的 `$(` 与 `` ` ``。
		if ch == '"' {
			inWord = true
			wordQuoted = true
			i++
			closed := false
			for i < n {
				c := cmd[i]
				if c == '"' {
					i++
					closed = true
					break
				}
				if c == '`' || (c == '$' && i+1 < n && cmd[i+1] == '(') {
					return nil, false
				}
				if c == '\\' && i+1 < n {
					nxt := cmd[i+1]
					if nxt == '\r' && i+2 < n && cmd[i+2] == '\n' {
						i += 3
						continue
					}
					if nxt == '\n' {
						i += 2
						continue
					}
					if nxt == '$' || nxt == '`' || nxt == '"' || nxt == '\\' {
						buf.WriteByte(nxt)
						i += 2
						continue
					}
				}
				buf.WriteByte(c)
				i++
			}
			if !closed {
				return nil, false
			}
			continue
		}
		// 反斜杠转义（含续行）。
		if ch == '\\' {
			if i+1 >= n {
				return nil, false
			}
			nxt := cmd[i+1]
			if nxt == '\r' && i+2 < n && cmd[i+2] == '\n' {
				i += 3
				continue
			}
			if nxt == '\n' {
				i += 2
				continue
			}
			inWord = true
			wordQuoted = true
			buf.WriteByte(nxt)
			i += 2
			continue
		}
		inWord = true
		buf.WriteByte(ch)
		i++
	}
	pushWord()
	if needRightOperand && len(curTokens) == 0 {
		return nil, false
	}
	if len(curTokens) > 0 {
		if !flushSegment("") {
			return nil, false
		}
	}
	if len(segments) == 0 {
		return nil, false
	}
	// 拒绝未引用的独立 `{` / `}` 词元（防止 shell 代码块）。
	for _, seg := range segments {
		for _, arg := range seg.Args {
			if arg == "{" || arg == "}" {
				return nil, false
			}
		}
	}
	return segments, true
}

func isSafeGitDirArg(dir string) bool {
	if dir == "" || strings.Contains(dir, "\x00") {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(dir), "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

func isSafePathInProject(cwd, projectDir, dir string) bool {
	if dir == "" || strings.Contains(dir, "\x00") {
		return false
	}
	if strings.TrimSpace(projectDir) == "" {
		return isSafeGitDirArg(dir)
	}
	cleanProj := filepath.Clean(projectDir)
	baseCwd := cleanProj
	if strings.TrimSpace(cwd) != "" {
		baseCwd = filepath.Clean(cwd)
	}
	target := dir
	if !filepath.IsAbs(target) {
		target = filepath.Join(baseCwd, target)
	}
	target = filepath.Clean(target)
	rel, err := filepath.Rel(cleanProj, target)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func isSafeReadOnlyShellCommand(rawInput map[string]any) bool {
	return isSafeReadOnlyShellCommandInDir(rawInput, "")
}

func isSafeReadOnlyShellCommandInDir(rawInput map[string]any, projectDir string) bool {
	cmd := extractShellCommand(rawInput)
	if cmd == "" {
		return false
	}
	segments, ok := parseShellPipeline(cmd)
	if !ok {
		return false
	}
	cwd := ""
	if strings.TrimSpace(projectDir) != "" {
		cwd = filepath.Clean(projectDir)
	}
	for _, seg := range segments {
		for _, ev := range seg.Env {
			if !acpSafeReadOnlyEnvKeys[ev.Key] {
				return false
			}
		}
		if len(seg.Args) == 0 {
			// 纯无害环境变量设置（无命令）不应放行，避免误判。
			return false
		}
		nextCwd, safe := isSafeReadOnlyArgs(seg.Args, cwd, projectDir)
		if !safe {
			return false
		}
		cwd = nextCwd
	}
	return true
}

// isSafeReadOnlyArgs 校验单个命令段（含安全包装器递归解包），返回更新后的虚拟 cwd。
func isSafeReadOnlyArgs(args []string, cwd, projectDir string) (string, bool) {
	if len(args) == 0 {
		return cwd, false
	}
	base := strings.ToLower(filepath.Base(args[0]))
	rest := args[1:]

	// 安全包装器递归解包。
	switch base {
	case "command":
		i := 0
		for i < len(rest) {
			if rest[i] == "-v" || rest[i] == "-V" {
				return cwd, len(rest) >= 2
			}
			if rest[i] == "--" {
				i++
				break
			}
			if strings.HasPrefix(rest[i], "-") {
				if rest[i] == "-p" {
					i++
					continue
				}
				return cwd, false
			}
			break
		}
		if i >= len(rest) {
			return cwd, false
		}
		return isSafeReadOnlyArgs(rest[i:], cwd, projectDir)
	case "time":
		i := 0
		for i < len(rest) {
			if rest[i] == "--" {
				i++
				break
			}
			if rest[i] == "-p" {
				i++
				continue
			}
			break
		}
		if i >= len(rest) {
			return cwd, false
		}
		return isSafeReadOnlyArgs(rest[i:], cwd, projectDir)
	case "timeout":
		i := 0
		for i < len(rest) {
			arg := rest[i]
			if arg == "--" {
				i++
				break
			}
			if arg == "-v" || arg == "--verbose" || arg == "--foreground" || arg == "--preserve-status" {
				i++
				continue
			}
			if arg == "-k" || arg == "-s" || arg == "--kill-after" || arg == "--signal" {
				if i+1 >= len(rest) {
					return cwd, false
				}
				i += 2
				continue
			}
			if strings.HasPrefix(arg, "--kill-after=") || strings.HasPrefix(arg, "--signal=") ||
				(strings.HasPrefix(arg, "-k") && len(arg) > 2) ||
				(strings.HasPrefix(arg, "-s") && len(arg) > 2) {
				i++
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return cwd, false
			}
			// 跳过时长参数。
			i++
			break
		}
		if i >= len(rest) {
			return cwd, false
		}
		return isSafeReadOnlyArgs(rest[i:], cwd, projectDir)
	case "xargs":
		i := 0
		for i < len(rest) {
			arg := rest[i]
			if arg == "--" {
				i++
				break
			}
			switch arg {
			case "-0", "-r", "--no-run-if-empty", "-t", "--verbose", "-x", "--null", "--exit":
				i++
			case "-n", "-L", "-P", "-I", "-d", "-E", "-s", "--max-args", "--max-procs", "--replace", "--delimiter", "--eof", "--max-chars":
				if i+1 >= len(rest) {
					return cwd, false
				}
				i += 2
			default:
				if strings.HasPrefix(arg, "--max-args=") || strings.HasPrefix(arg, "--max-procs=") ||
					strings.HasPrefix(arg, "--replace=") || strings.HasPrefix(arg, "--delimiter=") ||
					strings.HasPrefix(arg, "--eof=") || strings.HasPrefix(arg, "--max-chars=") ||
					(len(arg) > 2 && strings.HasPrefix(arg, "-") && strings.ContainsRune("nLPIdEs", rune(arg[1]))) {
					i++
					continue
				}
				if strings.HasPrefix(arg, "-") {
					return cwd, false
				}
				goto xargsDone
			}
		}
	xargsDone:
		if i >= len(rest) {
			// 无内层命令时 xargs 默认执行 echo。
			return cwd, true
		}
		return isSafeReadOnlyArgs(rest[i:], cwd, projectDir)
	}

	// 目录切换：校验仍在项目边界内并更新虚拟 cwd。
	if base == "cd" {
		i := 0
		if i < len(rest) && rest[i] == "--" {
			i++
		}
		targetArgs := rest[i:]
		if len(targetArgs) == 0 {
			// projectDir 非空时禁止裸 cd（避免跳到 $HOME）。
			return cwd, strings.TrimSpace(projectDir) == ""
		}
		if len(targetArgs) != 1 || targetArgs[0] == "-" {
			return cwd, false
		}
		dir := targetArgs[0]
		if !isSafePathInProject(cwd, projectDir, dir) {
			return cwd, false
		}
		if strings.TrimSpace(projectDir) != "" {
			if filepath.IsAbs(dir) {
				cwd = filepath.Clean(dir)
			} else {
				cwd = filepath.Clean(filepath.Join(cwd, dir))
			}
		}
		return cwd, true
	}

	if acpReadOnlyBuiltins[base] || acpPureReadOnlyCommands[base] {
		return cwd, true
	}

	switch base {
	case "tail":
		for _, arg := range rest {
			if arg == "--" {
				break
			}
			if arg == "-f" || arg == "-F" || arg == "--follow" || strings.HasPrefix(arg, "--follow=") {
				return cwd, false
			}
		}
		return cwd, true
	case "sort":
		for _, arg := range rest {
			if arg == "--" {
				break
			}
			if arg == "-o" || (strings.HasPrefix(arg, "-o") && len(arg) > 2) ||
				arg == "--output" || strings.HasPrefix(arg, "--output=") {
				return cwd, false
			}
		}
		return cwd, true
	case "yq":
		for _, arg := range rest {
			if arg == "--" {
				break
			}
			if arg == "-i" || arg == "--inplace" {
				return cwd, false
			}
		}
		return cwd, true
	case "find":
		for _, arg := range rest {
			low := strings.ToLower(arg)
			if low == "-exec" || low == "-execdir" || low == "-ok" || low == "-okdir" ||
				low == "-delete" || low == "-fprintf" || low == "-fprint" || low == "-fprint0" || low == "-fls" {
				return cwd, false
			}
		}
		return cwd, true
	case "sed":
		return cwd, isSafeSedArgs(rest)
	case "awk", "gawk", "mawk":
		return cwd, isSafeAwkArgs(rest)
	case "git":
		return cwd, isSafeGitArgs(rest, cwd, projectDir)
	case "openspec":
		if len(rest) == 0 {
			return cwd, false
		}
		switch strings.ToLower(rest[0]) {
		case "validate", "list", "show", "status", "view", "--version", "-v", "--help", "-h":
			return cwd, true
		}
		return cwd, false
	case "ruff":
		return cwd, isSafeRuffArgs(rest)
	case "go":
		return cwd, isSafeGoArgs(rest)
	}

	if acpVersionOnlyCommands[base] {
		if len(rest) == 1 {
			switch rest[0] {
			case "--version", "-V":
				return cwd, true
			case "-v":
				return cwd, base == "node" || base == "rustc"
			}
		}
		return cwd, false
	}

	return cwd, false
}

func isSafeSedArgs(args []string) bool {
	var exprs []string
	expectExpr := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if expectExpr {
			exprs = append(exprs, arg)
			expectExpr = false
			continue
		}
		if arg == "--" {
			// 若尚未通过 -e 提供表达式，第一个位置参数为表达式。
			if len(exprs) == 0 && i+1 < len(args) {
				exprs = append(exprs, args[i+1])
			}
			break
		}
		if arg == "-i" || strings.HasPrefix(arg, "-i") || arg == "--in-place" || strings.HasPrefix(arg, "--in-place=") ||
			arg == "-f" || strings.HasPrefix(arg, "-f") || arg == "--file" || strings.HasPrefix(arg, "--file=") {
			return false
		}
		if arg == "-e" || arg == "--expression" {
			if i+1 >= len(args) {
				return false
			}
			expectExpr = true
			continue
		}
		if strings.HasPrefix(arg, "--expression=") {
			exprs = append(exprs, strings.TrimPrefix(arg, "--expression="))
			continue
		}
		if strings.HasPrefix(arg, "-e") && len(arg) > 2 {
			exprs = append(exprs, arg[2:])
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			// 拒绝组合短选项里隐藏 -i 或 -f（如 -ni）。
			if !strings.HasPrefix(arg, "--") {
				for _, r := range arg[1:] {
					if r == 'i' || r == 'f' {
						return false
					}
					if r == 'e' {
						// 如 -ne '1,2p'
						expectExpr = true
						break
					}
				}
			}
			continue
		}
		if len(exprs) == 0 {
			exprs = append(exprs, arg)
		}
		// 后续非选项参数为输入文件名。
		break
	}
	if expectExpr || len(exprs) == 0 {
		return false
	}
	for _, expr := range exprs {
		if !isSafeSedExpr(expr) {
			return false
		}
	}
	return true
}

// isSafeSedExpr 解析 sed 表达式，拒绝 s/// 的 e/E/w/W flags 以及命令位上的 w/W/e/r/R。
func isSafeSedExpr(expr string) bool {
	i := 0
	n := len(expr)
	skipDelimited := func(delim byte) (int, bool) {
		for i < n {
			if expr[i] == '\\' && i+1 < n {
				i += 2
				continue
			}
			if expr[i] == delim {
				return i + 1, true
			}
			i++
		}
		return i, false
	}
	for i < n {
		// 跳过空白与分号。
		for i < n && (expr[i] == ' ' || expr[i] == '\t' || expr[i] == '\n' || expr[i] == '\r' || expr[i] == ';') {
			i++
		}
		if i >= n {
			break
		}
		// 注释行。
		if expr[i] == '#' {
			for i < n && expr[i] != '\n' {
				i++
			}
			continue
		}
		// 跳过地址部分（数字、$、~、+、,、/regex/、\cregexc）。
		for i < n {
			c := expr[i]
			if c == ' ' || c == '\t' {
				i++
				continue
			}
			if (c >= '0' && c <= '9') || c == '$' || c == '~' || c == '+' || c == ',' {
				i++
				continue
			}
			if c == '/' {
				i++
				next, ok := skipDelimited('/')
				if !ok {
					return false
				}
				i = next
				continue
			}
			if c == '\\' && i+1 < n {
				delim := expr[i+1]
				i += 2
				next, ok := skipDelimited(delim)
				if !ok {
					return false
				}
				i = next
				continue
			}
			break
		}
		for i < n && (expr[i] == ' ' || expr[i] == '\t') {
			i++
		}
		if i < n && expr[i] == '!' {
			i++
			for i < n && (expr[i] == ' ' || expr[i] == '\t') {
				i++
			}
		}
		if i >= n {
			break
		}
		cmd := expr[i]
		if cmd == ';' || cmd == '\n' || cmd == '\r' || cmd == '{' || cmd == '}' {
			i++
			continue
		}
		switch cmd {
		case 'w', 'W', 'e', 'r', 'R':
			return false
		case 's':
			i++
			if i >= n {
				return false
			}
			delim := expr[i]
			i++
			next, ok := skipDelimited(delim)
			if !ok {
				return false
			}
			i = next
			next, ok = skipDelimited(delim)
			if !ok {
				return false
			}
			i = next
			for i < n && expr[i] != ';' && expr[i] != '\n' && expr[i] != '\r' && expr[i] != '}' {
				f := expr[i]
				if f == 'e' || f == 'E' || f == 'w' || f == 'W' {
					return false
				}
				i++
			}
		case 'y':
			i++
			if i >= n {
				return false
			}
			delim := expr[i]
			i++
			next, ok := skipDelimited(delim)
			if !ok {
				return false
			}
			i = next
			next, ok = skipDelimited(delim)
			if !ok {
				return false
			}
			i = next
		case 'a', 'i', 'c':
			// 文本插入命令（仅修改 stdout，不写文件）：跳过到行尾。
			for i < n && expr[i] != '\n' {
				if expr[i] == '\\' && i+1 < n && expr[i+1] == '\n' {
					i += 2
					continue
				}
				i++
			}
		default:
			// 其余单字母/标签命令（p/P/d/D/n/N/h/H/g/G/x/q/Q/b/t/T/:/=/l 等）：跳过当前命令参数至分隔符。
			i++
			for i < n && expr[i] != ';' && expr[i] != '\n' && expr[i] != '\r' && expr[i] != '}' {
				i++
			}
		}
	}
	return true
}

func isSafeAwkArgs(args []string) bool {
	program := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if program == "" && i+1 < len(args) {
				program = args[i+1]
			}
			break
		}
		if arg == "-i" || strings.HasPrefix(arg, "-i") || arg == "--include" || strings.HasPrefix(arg, "--include=") ||
			arg == "-f" || strings.HasPrefix(arg, "-f") || arg == "--file" || strings.HasPrefix(arg, "--file=") {
			return false
		}
		if arg == "-F" || arg == "-v" || arg == "--field-separator" || arg == "--assign" {
			if i+1 >= len(args) {
				return false
			}
			i++
			continue
		}
		if strings.HasPrefix(arg, "-F") || strings.HasPrefix(arg, "-v") ||
			strings.HasPrefix(arg, "--field-separator=") || strings.HasPrefix(arg, "--assign=") {
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			continue
		}
		if program == "" {
			program = arg
		}
		break
	}
	if program == "" {
		return false
	}
	if acpDangerousAwkRe.MatchString(program) || strings.Contains(program, ">") || strings.Contains(program, "|") {
		return false
	}
	return true
}

func isSafeGitArgs(fields []string, cwd, projectDir string) bool {
	i := 0
	for i < len(fields) {
		arg := fields[i]
		switch arg {
		case "--no-pager", "-P", "--no-optional-locks", "--literal-pathspecs",
			"--glob-pathspecs", "--noglob-pathspecs", "--icase-pathspecs", "--bare":
			i++
		case "-C":
			if i+1 >= len(fields) || !isSafePathInProject(cwd, projectDir, fields[i+1]) {
				return false
			}
			i += 2
		default:
			if strings.HasPrefix(arg, "-C") && len(arg) > 2 {
				if !isSafePathInProject(cwd, projectDir, arg[2:]) {
					return false
				}
				i++
				continue
			}
			if arg == "--version" || arg == "--help" {
				return true
			}
			if strings.HasPrefix(arg, "-") {
				// 显式拒绝 -c、--config-env、--exec-path、--git-dir、--work-tree 等全局选项。
				return false
			}
			goto subcmd
		}
	}
subcmd:
	if i >= len(fields) {
		return false
	}
	sub := strings.ToLower(fields[i])
	args := fields[i+1:]

	// 对只读子命令统一拦截可写或可执行外部程序的危险参数。
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--output" || strings.HasPrefix(arg, "--output=") ||
			arg == "--ext-diff" || arg == "--textconv" ||
			arg == "--exec" || strings.HasPrefix(arg, "--exec=") {
			return false
		}
		if acpGitNoShortOutputSubcommands[sub] && (arg == "-o" || (strings.HasPrefix(arg, "-o") && len(arg) > 2)) {
			return false
		}
	}

	if acpGitReadOnlySubcommands[sub] {
		return true
	}

	switch sub {
	case "branch":
		listMode := false
		hasPositional := false
		afterDoubleDash := false
		for _, arg := range args {
			if afterDoubleDash {
				hasPositional = true
				continue
			}
			if arg == "--" {
				afterDoubleDash = true
				continue
			}
			switch arg {
			case "-d", "-D", "-m", "-M", "-c", "-C", "-f", "--delete", "--force",
				"--move", "--copy", "-u", "--set-upstream-to", "--unset-upstream",
				"--edit-description", "--create-reflog", "--track", "--no-track":
				return false
			case "-l", "--list":
				listMode = true
			default:
				if strings.HasPrefix(arg, "--set-upstream-to=") {
					return false
				}
				if strings.HasPrefix(arg, "-") {
					// 拒绝组合短参数里隐藏写选项。
					if !strings.HasPrefix(arg, "--") {
						for _, r := range arg[1:] {
							switch r {
							case 'd', 'D', 'm', 'M', 'c', 'C', 'f', 'u':
								return false
							case 'l':
								listMode = true
							}
						}
					}
					continue
				}
				hasPositional = true
			}
		}
		// 仅在带 -l/--list 时允许位置过滤模式，防止 `git branch new-br` 创建分支。
		return !hasPositional || listMode
	case "tag":
		if len(args) == 0 {
			return true
		}
		listOrVerify := false
		for _, arg := range args {
			if arg == "--" {
				break
			}
			switch arg {
			case "-l", "--list", "-v", "--verify":
				listOrVerify = true
			case "-a", "-s", "-u", "-m", "-F", "-d", "-f", "--annotate", "--sign", "--delete", "--force", "--message", "--file":
				return false
			default:
				if strings.HasPrefix(arg, "--message=") || strings.HasPrefix(arg, "--file=") || strings.HasPrefix(arg, "--local-user=") {
					return false
				}
				if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") {
					for _, r := range arg[1:] {
						switch r {
						case 'a', 's', 'u', 'm', 'F', 'd', 'f':
							return false
						case 'l', 'v':
							listOrVerify = true
						}
					}
				}
			}
		}
		return listOrVerify
	case "remote":
		if len(args) == 0 {
			return true
		}
		switch args[0] {
		case "-v", "--verbose", "show", "get-url":
			return true
		}
		return false
	case "stash":
		if len(args) == 0 {
			return false
		}
		switch args[0] {
		case "list", "show":
			return true
		}
		return false
	case "worktree":
		return len(args) >= 1 && args[0] == "list"
	case "submodule":
		return len(args) >= 1 && (args[0] == "status" || args[0] == "summary")
	case "config":
		hasReadOp := false
		for _, arg := range args {
			switch arg {
			case "--get", "--get-all", "--get-regexp", "--list", "-l":
				hasReadOp = true
			case "--unset", "--unset-all", "--add", "--replace-all", "--rename-section",
				"--remove-section", "--edit", "-e", "--file", "-f":
				return false
			default:
				if strings.HasPrefix(arg, "--file=") {
					return false
				}
			}
		}
		return hasReadOp
	case "reflog":
		if len(args) == 0 {
			return true
		}
		return args[0] == "show" || args[0] == "exists"
	case "notes":
		return len(args) >= 1 && (args[0] == "list" || args[0] == "show")
	}
	return false
}

func isSafeRuffArgs(args []string) bool {
	if len(args) == 0 {
		return false
	}
	sub := strings.ToLower(args[0])
	rest := args[1:]
	switch sub {
	case "version", "--version", "rule", "linter", "--help", "-h":
		return true
	case "check":
		for _, arg := range rest {
			if arg == "--" {
				break
			}
			if arg == "--fix" || arg == "--fix-only" || arg == "--unsafe-fixes" || arg == "--add-noqa" ||
				arg == "-o" || (strings.HasPrefix(arg, "-o") && len(arg) > 2) ||
				arg == "--output-file" || strings.HasPrefix(arg, "--output-file=") {
				return false
			}
		}
		return true
	case "format":
		checkOnly := false
		for _, arg := range rest {
			if arg == "--" {
				break
			}
			if arg == "--check" || arg == "--diff" {
				checkOnly = true
			}
		}
		return checkOnly
	}
	return false
}

func isSafeGoArgs(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch strings.ToLower(args[0]) {
	case "version", "list", "doc", "vet", "help":
		return true
	case "env":
		for _, arg := range args[1:] {
			if arg == "-w" || arg == "-u" || strings.HasPrefix(arg, "-w") || strings.HasPrefix(arg, "-u") {
				return false
			}
		}
		return true
	}
	return false
}

// unwrapCommandArgs 剥离常见包装器（command / time / timeout / xargs）返回实际执行命令参数。
func unwrapCommandArgs(args []string) []string {
	for len(args) > 0 {
		base := strings.ToLower(filepath.Base(args[0]))
		rest := args[1:]
		switch base {
		case "command":
			i := 0
			for i < len(rest) && (rest[i] == "-p" || rest[i] == "--") {
				i++
				if rest[i-1] == "--" {
					break
				}
			}
			args = rest[i:]
		case "time":
			i := 0
			for i < len(rest) && (rest[i] == "-p" || rest[i] == "--") {
				i++
				if rest[i-1] == "--" {
					break
				}
			}
			args = rest[i:]
		case "timeout":
			i := 0
			for i < len(rest) {
				arg := rest[i]
				if arg == "--" {
					i++
					break
				}
				if arg == "-v" || arg == "--verbose" || arg == "--foreground" || arg == "--preserve-status" {
					i++
					continue
				}
				if arg == "-k" || arg == "-s" || arg == "--kill-after" || arg == "--signal" {
					i += 2
					continue
				}
				if strings.HasPrefix(arg, "-") {
					i++
					continue
				}
				i++ // 时长参数
				break
			}
			args = rest[i:]
		case "xargs":
			i := 0
			for i < len(rest) {
				arg := rest[i]
				if arg == "--" {
					i++
					break
				}
				switch arg {
				case "-0", "-r", "--no-run-if-empty", "-t", "--verbose", "-x", "--null", "--exit":
					i++
				case "-n", "-L", "-P", "-I", "-d", "-E", "-s", "--max-args", "--max-procs", "--replace", "--delimiter", "--eof", "--max-chars":
					i += 2
				default:
					if strings.HasPrefix(arg, "-") {
						i++
						continue
					}
					args = rest[i:]
					goto nextLoop
				}
			}
			args = rest[i:]
		default:
			return args
		}
	nextLoop:
	}
	return args
}

func isDangerousSegment(args []string) bool {
	args = unwrapCommandArgs(args)
	if len(args) == 0 {
		return false
	}
	base := strings.ToLower(filepath.Base(args[0]))
	rest := args[1:]
	switch base {
	case "sudo", "su", "doas", "shutdown", "reboot", "poweroff", "halt", "mkfs", "fdisk", "parted":
		return true
	case "git":
		i := 0
		for i < len(rest) {
			arg := rest[i]
			if arg == "-C" || arg == "-c" || arg == "--git-dir" || arg == "--work-tree" || arg == "--config-env" || arg == "--exec-path" {
				i += 2
				continue
			}
			if strings.HasPrefix(arg, "-") {
				i++
				continue
			}
			break
		}
		if i < len(rest) {
			sub := strings.ToLower(rest[i])
			if sub == "commit" || sub == "push" {
				return true
			}
		}
	case "rm":
		recursive, force := false, false
		var targets []string
		afterDash := false
		for _, arg := range rest {
			if afterDash {
				targets = append(targets, arg)
				continue
			}
			if arg == "--" {
				afterDash = true
				continue
			}
			if arg == "--recursive" {
				recursive = true
				continue
			}
			if arg == "--force" {
				force = true
				continue
			}
			if strings.HasPrefix(arg, "-") && len(arg) > 1 && !strings.HasPrefix(arg, "--") {
				for _, r := range arg[1:] {
					if r == 'r' || r == 'R' {
						recursive = true
					} else if r == 'f' {
						force = true
					}
				}
				continue
			}
			targets = append(targets, arg)
		}
		if recursive && force {
			for _, tgt := range targets {
				clean := strings.TrimSpace(tgt)
				if clean == "/" || clean == "/*" || clean == "~" || clean == "$HOME" || clean == "${HOME}" {
					return true
				}
			}
		}
	case "dd":
		for _, arg := range rest {
			if strings.HasPrefix(strings.ToLower(arg), "if=") {
				return true
			}
		}
	case "chmod":
		recursive, mode777, rootTarget := false, false, false
		for _, arg := range rest {
			switch arg {
			case "-R", "--recursive":
				recursive = true
			case "777", "0777", "a=rwx":
				mode777 = true
			case "/", "/*":
				rootTarget = true
			}
		}
		if recursive && mode777 && rootTarget {
			return true
		}
	}
	if strings.HasPrefix(base, "mkfs.") {
		return true
	}
	return false
}

func isDangerousWriteCommand(rawInput map[string]any) bool {
	cmd := extractShellCommand(rawInput)
	if cmd == "" {
		return false
	}
	if segments, ok := parseShellPipeline(cmd); ok {
		for _, seg := range segments {
			if isDangerousSegment(seg.Args) {
				return true
			}
		}
		return false
	}
	// 解析失败时回退保守子串匹配。
	low := strings.ToLower(cmd)
	for _, pat := range []string{
		"sudo ", "rm -rf /", "rm -fr /", "git push", "git commit",
		"shutdown", "reboot", "mkfs", "dd if=", "chmod -r 777 /",
	} {
		if strings.Contains(low, pat) {
			return true
		}
	}
	fields := strings.Fields(low)
	if len(fields) > 0 && filepath.Base(fields[0]) == "sudo" {
		return true
	}
	return false
}
