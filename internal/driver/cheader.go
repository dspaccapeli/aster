package driver

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"aster-lang/internal/pkg"
)

// dependencyOption returns the number of separate arguments a make dependency option takes, or -1 for other flags.
func dependencyOption(flag string) int {
	switch flag {
	case "-M", "-MM", "-MD", "-MMD", "-MG", "-MP":
		return 0
	case "-MF", "-MT", "-MQ":
		return 1
	}
	if strings.HasPrefix(flag, "-MF") || strings.HasPrefix(flag, "-MT") || strings.HasPrefix(flag, "-MQ") {
		return 0
	}
	return -1
}

// cDependencyFlags owns ordinary dependency output flags. Forwarded preprocessor dependency options are
// preserved, but make the dependency data unreliable for caching.
func cDependencyFlags(flags []string, depFile string) ([]string, bool) {
	out := make([]string, 0, len(flags)+3)
	reliable := true
	for i := 0; i < len(flags); i++ {
		flag := flags[i]
		if flag == "-Xpreprocessor" && i+1 < len(flags) {
			i++
			reliable = reliable && dependencyOption(flags[i]) < 0
			out = append(out, flag, flags[i])
			continue
		}
		if args, ok := strings.CutPrefix(flag, "-Wp,"); ok {
			for arg := range strings.SplitSeq(args, ",") {
				reliable = reliable && dependencyOption(arg) < 0
			}
		}
		if n := dependencyOption(flag); n >= 0 {
			i += n
			continue
		}
		out = append(out, flag)
	}
	return append(out, "-MD", "-MF", depFile), reliable
}

// cInputStamps records files read by the C compiler, or returns nil if the dependency data is incomplete.
func cInputStamps(depFiles []string) map[string]string {
	stamps := make(map[string]string)
	for _, depFile := range depFiles {
		data, err := os.ReadFile(depFile)
		if err != nil {
			return nil
		}
		// A make rule: "main.o: main.c a.h \" and more files on the next lines.
		_, files, ok := strings.Cut(strings.ReplaceAll(string(data), "\\\n", " "), ": ")
		inputs := splitFlags(strings.ReplaceAll(files, "$$", "$"))
		if !ok || len(inputs) == 0 {
			return nil
		}
		for _, f := range inputs {
			stamp, ok := fileStamp(f)
			if !ok {
				return nil
			}
			stamps[f] = stamp
		}
	}
	return stamps
}

// cInputsUnchanged reports whether every C input still has its stamp.
func cInputsUnchanged(stamps map[string]string) bool {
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
