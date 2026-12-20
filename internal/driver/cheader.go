package driver

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"aster-lang/internal/pkg"
)

// headerStamps reads the files that a C compiler listed in depFile as included, and returns the stamp of each. Headers
// of C libraries are outside the project and can change without it, when a library is upgraded.
func headerStamps(depFiles []string) map[string]string {
	stamps := make(map[string]string)
	for _, depFile := range depFiles {
		data, err := os.ReadFile(depFile)
		if err != nil {
			continue
		}
		// A make rule: "main.o: main.c a.h \" and more files on the next lines.
		_, files, _ := strings.Cut(strings.ReplaceAll(string(data), "\\\n", " "), ": ")
		for _, f := range splitFlags(strings.ReplaceAll(files, "$$", "$")) {
			if stamp, ok := fileStamp(f); ok && filepath.Ext(f) != ".c" {
				stamps[f] = stamp
			}
		}
	}
	return stamps
}

// headersUnchanged reports whether every header still has its stamp.
func headersUnchanged(stamps map[string]string) bool {
	for f, want := range stamps {
		if stamp, ok := fileStamp(f); !ok || stamp != want {
			return false
		}
	}
	return true
}

// withHeaderHint says where a C function's header is named when the C compiler found no declaration for it.
func withHeaderHint(err error) error {
	undeclared := []string{"undeclared function", "implicit declaration of function", "implicitly declaring library function"}
	if !slices.ContainsFunc(undeclared, func(s string) bool { return strings.Contains(err.Error(), s) }) {
		return err
	}
	return fmt.Errorf("%s\nnote: a C header must declare every extern \"C\" function. Set the library's headers in %s: link = [{ name = \"openssl\", headers = [\"openssl/ssl.h\"] }]. For the package's own .c files, put a .h file next to them",
		strings.TrimRight(err.Error(), "\n"), pkg.ManifestFile)
}
