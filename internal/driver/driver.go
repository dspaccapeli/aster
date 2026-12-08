package driver

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"aster-lang/internal/borrow"
	"aster-lang/internal/codegen"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/types"
)

type Options struct {
	RuntimeDir string
	Output     string
	Release    bool
	CC         string
}

// CheckSource runs lexer -> parser -> type checker on in-memory source and returns emitted C11 on success.
func CheckSource(filename string, src []byte) (string, string, error) {
	fs := diag.NewFileSet()
	diags := &diag.Bag{}
	f := fs.AddFile(filename, src)

	toks := lexer.Scan(f, diags)
	astFile := parser.Parse(f.ID, toks, diags)
	if diags.HasErrors() {
		return "", diags.Format(fs), errors.New("syntax error")
	}

	checked := types.Check(astFile, diags)
	if diags.HasErrors() {
		return "", diags.Format(fs), errors.New("type error")
	}

	drops := borrow.Check(checked, diags)
	if diags.HasErrors() {
		return "", diags.Format(fs), errors.New("borrow error")
	}

	cSrc := codegen.EmitC11("main", checked, drops)
	return cSrc, "", nil
}

// BuildFile compiles a single .aster file to a native binary.
func BuildFile(srcPath string, opts Options) (string, error) {
	src, err := os.ReadFile(srcPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", srcPath, err)
	}

	cSrc, diagText, err := CheckSource(srcPath, src)
	if err != nil {
		return "", fmt.Errorf("%s", diagText)
	}

	runtimeDir := opts.RuntimeDir
	if runtimeDir == "" {
		runtimeDir = findRuntimeDir(srcPath)
	}

	tmpDir, err := os.MkdirTemp("", "aster-build-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	cFile := filepath.Join(tmpDir, "main.c")
	if err := os.WriteFile(cFile, []byte(cSrc), 0644); err != nil {
		return "", err
	}

	outBin := opts.Output
	if outBin == "" {
		base := filepath.Base(srcPath)
		ext := filepath.Ext(base)
		outBin = base[:len(base)-len(ext)]
	}

	ccCfg := ResolveCC(opts.CC)
	ccCfg.Release = opts.Release
	if err := CompileC(ccCfg, cFile, runtimeDir, outBin); err != nil {
		return "", err
	}
	return outBin, nil
}

// RunFile builds a single .aster file to a temp binary, executes it, and returns its exit code.
func RunFile(srcPath string, opts Options) (int, error) {
	tmpDir, err := os.MkdirTemp("", "aster-run-*")
	if err != nil {
		return 1, err
	}
	defer os.RemoveAll(tmpDir)

	opts.Output = filepath.Join(tmpDir, "app")
	binPath, err := BuildFile(srcPath, opts)
	if err != nil {
		return 1, err
	}

	cmd := exec.Command(binPath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return 1, err
	}
	return 0, nil
}

func findRuntimeDir(srcPath string) string {
	if _, err := os.Stat("runtime/runtime.h"); err == nil {
		abs, _ := filepath.Abs("runtime")
		return abs
	}
	dir := filepath.Dir(srcPath)
	for i := 0; i < 6; i++ {
		cand := filepath.Join(dir, "runtime", "runtime.h")
		if _, err := os.Stat(cand); err == nil {
			abs, _ := filepath.Abs(filepath.Dir(cand))
			return abs
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "runtime"
}
