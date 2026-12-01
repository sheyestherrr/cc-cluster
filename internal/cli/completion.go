package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// completionCmd 输出各 shell 的补全脚本，或为当前 shell 启用补全。补全脚本本身只是转调
// cc-cluster __complete，候选由程序给出，所以更新程序后新增的命令同样可以补全，不必重新安装。
func (a *app) completionCmd() *cobra.Command {
	script := func(shell, short string, gen func(root *cobra.Command, w io.Writer) error) *cobra.Command {
		return &cobra.Command{
			Use:   shell,
			Short: short,
			Args:  noArgs,
			RunE:  func(cmd *cobra.Command, _ []string) error { return gen(cmd.Root(), a.out) },
		}
	}
	return group("completion", "命令补全：为当前 shell 启用补全，或输出补全脚本",
		a.completionInstallCmd(),
		script("bash", "输出 bash 的补全脚本（需要 bash-completion）", func(r *cobra.Command, w io.Writer) error { return r.GenBashCompletionV2(w, true) }),
		script("zsh", "输出 zsh 的补全脚本", func(r *cobra.Command, w io.Writer) error { return r.GenZshCompletion(w) }),
		script("fish", "输出 fish 的补全脚本", func(r *cobra.Command, w io.Writer) error { return r.GenFishCompletion(w, true) }),
	)
}

// 写入 shell 启动文件的内容放在这两行之间；重复执行时只替换这一段。
const (
	rcBegin = "# >>> cc-cluster >>>"
	rcEnd   = "# <<< cc-cluster <<<"
)

func (a *app) completionInstallCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "install",
		Short: "为当前 shell 启用命令补全；程序所在的目录不在 PATH 中时一并加入",
		Long: `为当前 shell 启用命令补全；程序所在的目录不在 PATH 中时一并加入。

  bash  补全脚本写入 ~/.local/share/bash-completion/completions/，由 bash-completion 自动加载
  fish  补全脚本写入 ~/.config/fish/completions/，由 fish 自动加载
  zsh   在 ~/.zshrc 中加入加载补全的一行

需要修改 shell 的启动文件时，先列出要加入的内容并询问；写入的内容位于 "` + rcBegin + `" 与
"` + rcEnd + `" 之间，重复执行只替换这一段。不在终端中运行时不修改启动文件，只输出要加入的内容。`,
		Args: noArgs,
	}
	shell := cmd.Flags().String("shell", "", "shell 的类型：bash、zsh 或 fish；默认取自环境变量 SHELL")
	valueKind(cmd.Flags(), "shell", "shell-type")
	yes := cmd.Flags().Bool("yes", false, "不询问，直接修改启动文件")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		env, err := currentShellEnv(*shell)
		if err != nil {
			return err
		}
		p, err := planCompletion(cmd.Root(), env)
		if err != nil {
			return err
		}
		return a.applyCompletion(p, *yes)
	}
	return cmd
}

// shellEnv 是决定补全安装位置所需的环境。
type shellEnv struct {
	shell, home, dataHome, configHome, zdotdir, bashUserDir string
	// binDir 是程序所在的目录；inPath 表示 PATH 中已能找到 cc-cluster。
	binDir string
	inPath bool
	// bashCompletion 表示本机装有 bash-completion。
	bashCompletion bool
}

func currentShellEnv(shell string) (shellEnv, error) {
	if shell == "" {
		shell = filepath.Base(os.Getenv("SHELL"))
	}
	if shell != "bash" && shell != "zsh" && shell != "fish" {
		return shellEnv{}, fmt.Errorf("不支持为 %q 启用命令补全；请用 --shell 指定 bash、zsh 或 fish", shell)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return shellEnv{}, fmt.Errorf("无法确定用户的 HOME：%w", err)
	}
	env := shellEnv{
		shell: shell, home: home,
		dataHome:    os.Getenv("XDG_DATA_HOME"),
		configHome:  os.Getenv("XDG_CONFIG_HOME"),
		zdotdir:     os.Getenv("ZDOTDIR"),
		bashUserDir: os.Getenv("BASH_COMPLETION_USER_DIR"),
	}
	if exe, err := os.Executable(); err == nil {
		env.binDir = filepath.Dir(exe)
	}
	_, err = exec.LookPath("cc-cluster")
	env.inPath = err == nil
	for _, f := range bashCompletionScripts {
		if _, err := os.Stat(f); err == nil {
			env.bashCompletion = true
			break
		}
	}
	return env, nil
}

// bashCompletionScripts 是 bash-completion 在常见系统上的位置。
var bashCompletionScripts = []string{
	"/usr/share/bash-completion/bash_completion",
	"/etc/bash_completion",
	"/usr/local/share/bash-completion/bash_completion",
	"/usr/local/etc/profile.d/bash_completion.sh",
	"/opt/homebrew/share/bash-completion/bash_completion",
	"/opt/homebrew/etc/profile.d/bash_completion.sh",
}

// completionPlan 是为某个 shell 启用补全要做的事。
type completionPlan struct {
	// file 与 script：补全脚本的位置与内容；file 为空表示不写补全脚本。
	file   string
	script []byte
	// rc 与 lines：需要写入启动文件的内容（不含起止标记）；lines 为空表示不修改启动文件。
	rc    string
	lines []string
	// pathDir 不为空时，lines 中包含将它加入 PATH 的一行。
	pathDir string
	// rcCompletion 表示 lines 中包含加载补全的内容。
	rcCompletion bool
	// noBashCompletion 表示 shell 为 bash 而本机未装 bash-completion。
	noBashCompletion bool
}

func planCompletion(root *cobra.Command, env shellEnv) (completionPlan, error) {
	or := func(v, def string) string {
		if v != "" {
			return v
		}
		return def
	}
	dataHome := or(env.dataHome, filepath.Join(env.home, ".local", "share"))
	configHome := or(env.configHome, filepath.Join(env.home, ".config"))
	var p completionPlan
	var buf bytes.Buffer
	var err error
	switch env.shell {
	case "bash":
		p.file = filepath.Join(or(env.bashUserDir, filepath.Join(dataHome, "bash-completion")), "completions", "cc-cluster")
		err = root.GenBashCompletionV2(&buf, true)
		p.rc = filepath.Join(env.home, ".bashrc")
		p.noBashCompletion = !env.bashCompletion
	case "zsh":
		p.rc = filepath.Join(or(env.zdotdir, env.home), ".zshrc")
		p.lines = []string{
			"(( $+functions[compdef] )) || { autoload -Uz compinit && compinit }",
			"source <(cc-cluster completion zsh)",
		}
		p.rcCompletion = true
	case "fish":
		p.file = filepath.Join(configHome, "fish", "completions", "cc-cluster.fish")
		err = root.GenFishCompletion(&buf, true)
		p.rc = filepath.Join(configHome, "fish", "conf.d", "cc-cluster.fish")
	default:
		return p, fmt.Errorf("不支持为 %q 启用命令补全；请用 --shell 指定 bash、zsh 或 fish", env.shell)
	}
	p.script = buf.Bytes()
	if !env.inPath && env.binDir != "" {
		p.pathDir = env.binDir
		dir := env.binDir
		if rel, err := filepath.Rel(env.home, dir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			dir = "$HOME/" + filepath.ToSlash(rel)
		}
		line := fmt.Sprintf(`export PATH="%s:$PATH"`, dir)
		if env.shell == "fish" {
			line = fmt.Sprintf(`contains -- "%s" $PATH; or set -gx PATH "%s" $PATH`, dir, dir)
		}
		p.lines = append([]string{line}, p.lines...)
	}
	return p, err
}

func (a *app) applyCompletion(p completionPlan, yes bool) error {
	if p.file != "" {
		if err := writeKeepMode(p.file, p.script); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "已安装命令补全：%s\n", p.file)
	}
	if p.noBashCompletion {
		fmt.Fprintln(a.errw, "提醒：未检测到 bash-completion，bash 的命令补全需要它，安装后新开终端生效。"+
			"Debian、Ubuntu：sudo apt install bash-completion；RHEL、Rocky、Fedora：sudo dnf install bash-completion；macOS：brew install bash-completion@2")
	}
	if len(p.lines) == 0 {
		fmt.Fprintln(a.out, "新开终端后生效。")
		return nil
	}
	old, err := os.ReadFile(p.rc)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	updated := withRCBlock(string(old), p.lines)
	if updated == string(old) {
		fmt.Fprintf(a.out, "%s 中已有所需的内容，新开终端后生效。\n", p.rc)
		return nil
	}
	var what string
	switch {
	case p.rcCompletion && p.pathDir != "":
		what = fmt.Sprintf("启用命令补全并将 %s 加入 PATH，", p.pathDir)
	case p.rcCompletion:
		what = "启用命令补全"
	default:
		what = fmt.Sprintf("将 %s 加入 PATH ", p.pathDir)
	}
	fmt.Fprintf(a.out, "%s需要在 %s 中加入：\n", what, p.rc)
	for _, l := range append(append([]string{rcBegin}, p.lines...), rcEnd) {
		fmt.Fprintf(a.out, "  %s\n", l)
	}
	ok := yes
	if !ok && a.interactive {
		if ok, err = a.confirm(fmt.Sprintf("是否写入 %s？", p.rc), true); err != nil {
			return err
		}
	}
	if !ok {
		fmt.Fprintf(a.out, "未修改 %s。需要时将上述内容加入该文件，或执行 cc-cluster completion install。\n", p.rc)
		return nil
	}
	if err := writeKeepMode(p.rc, []byte(updated)); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "已写入 %s，新开终端后生效。\n", p.rc)
	return nil
}

// withRCBlock 把 lines 放进启动文件内容中由起止标记围起的一段：已有这一段时原位替换，否则追加到末尾。
func withRCBlock(content string, lines []string) string {
	block := rcBegin + "\n" + strings.Join(lines, "\n") + "\n" + rcEnd + "\n"
	if i := strings.Index(content, rcBegin+"\n"); i >= 0 {
		if j := strings.Index(content[i:], rcEnd); j >= 0 {
			end := i + j + len(rcEnd)
			if end < len(content) && content[end] == '\n' {
				end++
			}
			return content[:i] + block + content[end:]
		}
	}
	if content != "" {
		if !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		content += "\n"
	}
	return content + block
}

// writeKeepMode 写入文件：先写到同目录的临时文件再改名，已有文件保留原来的权限；
// path 是符号链接时写入它指向的文件（启动文件常由 dotfiles 工具链接到别处）。
func writeKeepMode(path string, data []byte) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	mode := fs.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// completionInstalled 判断当前 shell 是否已启用补全：补全脚本已写入，或启动文件中已加载补全。
// 无法判断（例如 shell 不受支持）时返回 true，以免给出无用的提示。
func completionInstalled(root *cobra.Command) bool {
	env, err := currentShellEnv("")
	if err != nil {
		return true
	}
	p, err := planCompletion(root, env)
	if err != nil {
		return true
	}
	if p.file != "" {
		_, err := os.Stat(p.file)
		return err == nil
	}
	b, err := os.ReadFile(p.rc)
	return err == nil && bytes.Contains(b, []byte("cc-cluster completion"))
}
