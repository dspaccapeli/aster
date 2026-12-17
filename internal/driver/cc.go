package driver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

type CCConfig struct {
	Compiler  string
	Sysroot   string
	Release   bool
	Sanitizer string // optional: "thread", "address", or "undefined"
}

// ResolveCC finds a working C11 compiler (preferring direct CLT clang on macOS to avoid xcrun shim issues).
func ResolveCC(explicit string) CCConfig {
	if explicit != "" {
		return CCConfig{Compiler: explicit}
	}
	if envCC := os.Getenv("CC"); envCC != "" {
		return CCConfig{Compiler: envCC}
	}
	if runtime.GOOS == "darwin" {
		const cltClang = "/Library/Developer/CommandLineTools/usr/bin/clang"
		const cltSDK = "/Library/Developer/CommandLineTools/SDKs/MacOSX.sdk"
		if _, err := os.Stat(cltClang); err == nil {
			cfg := CCConfig{Compiler: cltClang}
			if _, err := os.Stat(cltSDK); err == nil {
				cfg.Sysroot = cltSDK
			}
			return cfg
		}
	}
	return CCConfig{Compiler: "clang"}
}

func isTCC(compiler string) bool {
	return filepath.Base(compiler) == "tcc"
}

// CompileC compiles C11 source files (a program and the runtime's) into a native executable.
func CompileC(cfg CCConfig, cFiles []string, includeDir, outBin string) error {
	var args []string
	if isTCC(cfg.Compiler) {
		args = append([]string{"-I", includeDir}, cFiles...)
		args = append(args, "-lpthread", "-o", outBin)
	} else {
		args = []string{"-std=c11", "-fwrapv", "-fno-strict-aliasing"}
		if cfg.Release {
			args = append(args, "-O2", "-flto")
		} else {
			args = append(args, "-O0", "-g")
		}
		if cfg.Sysroot != "" {
			args = append(args, "-isysroot", cfg.Sysroot)
		}
		if cfg.Sanitizer != "" {
			args = append(args, "-fsanitize="+cfg.Sanitizer)
			if cfg.Sanitizer == "undefined" {
				args = append(args, "-fno-sanitize-recover=undefined")
			}
		}
		args = append(args, "-I", includeDir)
		args = append(args, cFiles...)
		args = append(args, "-lpthread", "-o", outBin)
	}

	cmd := exec.Command(cfg.Compiler, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("C compilation failed (%s): %v\n%s", cfg.Compiler, err, string(out))
	}
	return nil
}

// CompileToObject compiles a single C11 translation unit into a `.o` object file.
func CompileToObject(cfg CCConfig, cFile string, includeDirs []string, outObj string) error {
	var args []string
	if isTCC(cfg.Compiler) {
		for _, inc := range includeDirs {
			args = append(args, "-I", inc)
		}
		args = append(args, "-c", cFile, "-o", outObj)
	} else {
		args = []string{"-std=c11", "-fwrapv", "-fno-strict-aliasing"}
		if cfg.Release {
			args = append(args, "-O2", "-flto")
		} else {
			args = append(args, "-O0", "-g")
		}
		if cfg.Sysroot != "" {
			args = append(args, "-isysroot", cfg.Sysroot)
		}
		if cfg.Sanitizer != "" {
			args = append(args, "-fsanitize="+cfg.Sanitizer)
			if cfg.Sanitizer == "undefined" {
				args = append(args, "-fno-sanitize-recover=undefined")
			}
		}
		for _, inc := range includeDirs {
			args = append(args, "-I", inc)
		}
		args = append(args, "-c", cFile, "-o", outObj)
	}

	cmd := exec.Command(cfg.Compiler, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("C object compilation failed (%s): %v\n%s", cfg.Compiler, err, string(out))
	}
	return nil
}

// LinkObjects links one or more `.o` files into a native executable.
func LinkObjects(cfg CCConfig, objFiles []string, outBin string) error {
	var args []string
	if !isTCC(cfg.Compiler) {
		if cfg.Release {
			args = append(args, "-flto")
		}
		if cfg.Sysroot != "" {
			args = append(args, "-isysroot", cfg.Sysroot)
		}
		if cfg.Sanitizer != "" {
			args = append(args, "-fsanitize="+cfg.Sanitizer)
			if cfg.Sanitizer == "undefined" {
				args = append(args, "-fno-sanitize-recover=undefined")
			}
		}
	}
	args = append(args, objFiles...)
	args = append(args, "-lpthread", "-o", outBin)

	cmd := exec.Command(cfg.Compiler, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("linking failed (%s): %v\n%s", cfg.Compiler, err, string(out))
	}
	return nil
}
