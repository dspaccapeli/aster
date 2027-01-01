package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"aster-lang/internal/codegen"
	"aster-lang/internal/driver"
)

func runInitCmd(args []string, stdout, stderr io.Writer) int {
	dir := "."
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		usage(stdout)
		return 0
	}
	if len(args) > 1 || (len(args) == 1 && (args[0] == "" || strings.HasPrefix(args[0], "-"))) {
		fmt.Fprintln(stderr, "Usage: aster init [name]")
		return 2
	}
	if len(args) == 1 {
		dir = args[0]
	}
	if err := initProject(dir); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Created project in %s\n\nNext steps:\n", dir)
	if filepath.Clean(dir) != "." {
		fmt.Fprintf(stdout, "  cd '%s'\n", strings.ReplaceAll(dir, "'", "'\\''"))
	}
	fmt.Fprintln(stdout, "  aster run\n  aster test\n  aster build")
	return 0
}

func initProject(dir string) (err error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	name := filepath.Base(abs)
	files := []string{"aster.pkg", "main.aster", "main_test.aster", ".gitignore"}
	// Check every destination before making the first file, including dangling symlinks.
	for _, file := range files {
		path := filepath.Join(abs, file)
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("%s already exists", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	templates, err := driver.TemplatesDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(abs, 0755); err != nil {
		return err
	}
	var created []string
	defer func() {
		if err != nil {
			for _, path := range created {
				os.Remove(path)
			}
		}
	}()
	for _, file := range files {
		template := strings.TrimPrefix(file, ".") + ".tmpl"
		data, err := os.ReadFile(filepath.Join(templates, template))
		if err != nil {
			return err
		}
		text := string(data)
		switch file {
		case "aster.pkg":
			text = fmt.Sprintf(text, name)
		case ".gitignore":
			text = fmt.Sprintf(text, codegen.SanitizePkgName(name))
		}
		path := filepath.Join(abs, file)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		created = append(created, path)
		_, err = f.WriteString(text)
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}
