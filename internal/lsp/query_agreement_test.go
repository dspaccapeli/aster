package lsp

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"aster-lang/internal/driver"
	"aster-lang/internal/query"
	"aster-lang/internal/semantic"
)

// `aster query references` and "go to definition" say the same: at each name in the source, the editor goes to a declaration
// exactly if that name is among the references of the declaration.
func TestDefinitionAgreesWithQuery(t *testing.T) {
	project := t.TempDir()
	for name, text := range map[string]string{
		"shapes/shapes.aster": `pub trait Area { fn area(self) -> i32 }
pub enum Shade { Light, Dark(i32) }
pub const LIMIT = 3
pub struct Point { pub x: i32, y: i32 }
impl Point { pub fn new(x: i32) -> Point { return Point { x: x, y: LIMIT } } }
impl Area for Point { fn area(self) -> i32 { return self.x * self.y } }
pub fn total<T: Area>(t: T) -> i32 { return t.area() }
`,
		"app/main.aster": `import "shapes"
import "std/vec"
struct Point { x: i32 }
impl shapes.Area for Point { fn area(self) -> i32 { return self.x } }
fn depth(s: shapes.Shade) -> i32 {
    match s {
        shapes.Shade.Light => { return shapes.LIMIT },
        shapes.Shade.Dark(x) => { return x },
    }
}
fn main() {
    var all = vec.Vec<shapes.Point>.new()
    all.push(shapes.Point.new(2))
    let total = shapes.total(Point { x: 1 }) + all[0].x
    _ = total + depth(shapes.Shade.Dark(helper()))
}
`,
		"app/more.aster":      "import \"shapes\"\nfn helper() -> i32 { let LIMIT = 1; return LIMIT + shapes.LIMIT }\n",
		"app/main_test.aster": "import \"std/test\"\n@test\nfn helps() { test.eq(helper(), 4) }\n",
	} {
		file := filepath.Join(project, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	std, err := filepath.Abs("../../std")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dir     string
		atLeast int // references, so that the test does not pass because nothing is found
	}{{project, 35}, {std, 2000}} {
		t.Run(filepath.Base(tc.dir), func(t *testing.T) { checkAgreement(t, tc.dir, tc.atLeast) })
	}
}

func checkAgreement(t *testing.T, dir string, atLeast int) {
	ws, err := driver.LoadWorkspace(dir+"/...", driver.Options{})
	if err != nil {
		t.Fatal(err)
	}
	key := func(uri string, p Position) string {
		return fmt.Sprintf("%s:%d:%d", uri, p.Line+1, p.Character+1)
	}
	cache := make(semantic.ASTCache)
	analyses := make(map[string]*driver.AnalysisResult)
	editor := make(map[string][]string) // the uses of the declaration at a place
	word := regexp.MustCompile(`[A-Za-z_][A-Za-z_0-9]*`)
	for _, p := range ws.Packages() {
		if len(p.Errors) > 0 {
			t.Fatalf("%s: %+v", p.Name, p.Errors)
		}
		if !p.Target {
			continue
		}
		for _, file := range p.Files {
			src, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			res := driver.AnalyzeFile(file, nil, driver.Options{})
			analyses[file] = res
			r := newResolver(res, nil, cache)
			for i, line := range regexp.MustCompile(`\r?\n`).Split(string(src), -1) {
				for _, m := range word.FindAllStringIndex(line, -1) {
					pos := Position{Line: i, Character: len([]rune(line[:m[0]]))}
					off, ok := positionToOffset(res.FileSet, res.Checked.File.FileID, file, pos)
					if !ok {
						t.Fatalf("no offset for %s:%v", file, pos)
					}
					if def, ok := r.Definition(off); ok {
						loc := spanToLSPLocation(def.Files, def.Span)
						use, decl := key(pathToURI(file), pos), key(loc.URI, loc.Range.Start)
						if use != decl {
							editor[decl] = append(editor[decl], use)
						}
					}
				}
			}
		}
	}

	ix := query.New(ws)
	total := 0
	for _, p := range ws.Packages() {
		for _, s := range ix.In(p) {
			if strings.HasSuffix(s.Name, semantic.IndexAccessor) {
				continue // the editor has no definition for the bracket of v[i]
			}
			_, uses, _, err := ix.References(s.Name)
			if err != nil {
				t.Errorf("%s: %v", s.Name, err)
				continue
			}
			var got []string
			for _, u := range uses {
				got = append(got, fmt.Sprintf("%s:%d:%d", pathToURI(u.At.File), u.At.Start.Line, u.At.Start.Column))
			}
			want := editor[fmt.Sprintf("%s:%d:%d", pathToURI(s.At.File), s.At.Start.Line, s.At.Start.Column)]
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("%s:\n query  %v\n editor %v", s.Name, got, want)
			}
			total += len(got)

			// "Find references" on the declaration has those in its own package.
			res := analyses[s.At.File]
			if res == nil {
				continue // not in the target
			}
			got = slices.DeleteFunc(got, func(use string) bool {
				return !slices.ContainsFunc(p.Files, func(file string) bool { return strings.HasPrefix(use, pathToURI(file)+":") })
			})
			want = nil
			locs, _ := computeReferences(res, s.At.File, Position{Line: s.At.Start.Line - 1, Character: s.At.Start.Column - 1}, false, nil, cache)
			for _, loc := range locs {
				want = append(want, key(loc.URI, loc.Range.Start))
			}
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("%s:\n query            %v\n find references  %v", s.Name, got, want)
			}
		}
	}
	if total < atLeast {
		t.Errorf("only %d references", total)
	}
}
