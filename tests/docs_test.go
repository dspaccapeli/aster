package tests

import (
	"bytes"
	"fmt"
	"html"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// These tests keep the website's code correct. In a page of the tutorial (site/book/src/learn), the fence of a code block
// says what it is:
//
//	rust           a whole program, which has to compile
//	rust,error     a whole program that does not compile
//	rust,test      the main_test.aster of the program before it
//	text           what the block before it gives: what the program prints, the compiler's error, or what aster test prints
//	text,input     what the program before it reads from its standard input
//	c,file=add.c   in any language: another file of the project, for the programs after it on the page
//
// An sh block after a program that says "aster run -- ..." gives it these arguments. Other blocks are not checked.

type docBlock struct {
	line int // of the opening fence
	info string
	code string
}

func docBlocks(t *testing.T, path string) []docBlock {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var blocks []docBlock
	open := false
	for i, line := range strings.Split(string(data), "\n") {
		info, fence := strings.CutPrefix(line, "```")
		switch {
		case fence && !open:
			blocks = append(blocks, docBlock{line: i + 1, info: info})
			open = true
		case fence:
			open = false
		case open:
			blocks[len(blocks)-1].code += line + "\n"
		}
	}
	if open {
		t.Fatalf("%s:%d: code block without an end", path, blocks[len(blocks)-1].line)
	}
	return blocks
}

// docExample is a program with the blocks that belong to it, which are nil if the page does not have them.
type docExample struct {
	docBlock
	files            map[string]string // the other files of the project, by path
	args             []string
	input, output    *string
	test, testOutput *string
}

func docExamples(t *testing.T, path string) (examples []docExample) {
	t.Helper()
	files := map[string]string{}
	for _, b := range docBlocks(t, path) {
		if _, name, ok := strings.Cut(b.info, ",file="); ok {
			files[name] = b.code
			continue
		}
		var last *docExample
		if len(examples) > 0 {
			last = &examples[len(examples)-1]
		}
		fail := func(msg string) { t.Errorf("%s:%d: %s", path, b.line, msg) }
		switch b.info {
		case "rust", "rust,error":
			examples = append(examples, docExample{docBlock: b, files: maps.Clone(files)})
		case "sh":
			if args, ok := strings.CutPrefix(b.code, "aster run -- "); ok && last != nil {
				last.args = strings.Fields(args)
			}
		case "text", "text,input", "rust,test":
			if last == nil {
				fail("needs a program before it")
				continue
			}
			field := &last.output
			switch {
			case b.info == "rust,test":
				field = &last.test
			case b.info == "text,input":
				field = &last.input
			case last.test != nil:
				field = &last.testOutput
			}
			if *field != nil {
				fail("the program before it already has one")
				continue
			}
			*field = &b.code
		default:
			if strings.HasPrefix(b.info, "rust") || strings.HasPrefix(b.info, "text") || b.info == "" {
				fail(fmt.Sprintf("unknown kind of code block %q", b.info))
			}
		}
	}
	return examples
}

func TestTutorial(t *testing.T) {
	t.Parallel()
	pages, err := filepath.Glob("../site/book/src/learn/*.md")
	if err != nil || len(pages) == 0 {
		t.Fatalf("no tutorial pages: %v", err)
	}
	for _, page := range pages {
		for _, ex := range docExamples(t, page) {
			t.Run(fmt.Sprintf("%s:%d", filepath.Base(page), ex.line), func(t *testing.T) {
				t.Parallel()
				checkDocExample(t, ex)
			})
		}
	}
}

var testTime = regexp.MustCompile(`\([0-9.]+[mu]?s\)`)

func checkDocExample(t *testing.T, ex docExample) {
	root := writeProject(t, map[string]string{"hello/aster.pkg": `name = "hello"`, "hello/main.aster": ex.code})
	dir := filepath.Join(root, "hello")
	for name, text := range ex.files {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(name)), text)
	}
	opts := packageOptions(t)
	opts.Output = filepath.Join(root, "app")
	_, err := driver.BuildProject(root, "hello", opts)

	if ex.info == "rust,error" {
		if err == nil {
			t.Fatal("this compiles, but the page says that it does not")
		}
		if ex.output == nil {
			t.Fatal("the page does not show the error")
		}
		// The page leaves out the directory.
		compareDoc(t, "the compiler's error", strings.ReplaceAll(err.Error(), dir+"/", ""), *ex.output)
		return
	}
	if err != nil {
		t.Fatalf("this does not compile:\n%v", err)
	}

	if ex.output != nil {
		cmd := exec.Command(opts.Output, ex.args...)
		cmd.Dir = dir
		if ex.input != nil {
			cmd.Stdin = strings.NewReader(*ex.input)
		}
		out, err := cmd.CombinedOutput()
		if _, exited := err.(*exec.ExitError); err != nil && !exited {
			t.Fatal(err)
		}
		compareDoc(t, "what the program prints", string(out), *ex.output)
	}

	if ex.test != nil {
		writeFile(t, filepath.Join(dir, "main_test.aster"), *ex.test)
		var out bytes.Buffer
		if _, err := driver.RunTests(dir, driver.TestOptions{Build: packageOptions(t), Stdout: &out}); err != nil {
			t.Fatalf("aster test: %v", err)
		}
		if ex.testOutput == nil {
			t.Fatal("the page does not show what the test prints")
		}
		compareDoc(t, "what aster test prints", testTime.ReplaceAllString(out.String(), "(time)"),
			testTime.ReplaceAllString(*ex.testOutput, "(time)"))
	}
}

func compareDoc(t *testing.T, what, got, want string) {
	t.Helper()
	if got, want := strings.TrimSpace(got), strings.TrimSpace(want); got != want {
		t.Errorf("%s has changed.\nnow:\n%s\n\non the page:\n%s", what, got, want)
	}
}

// The first program of the tutorial is the one that aster init writes.
func TestTutorialStartsWithInit(t *testing.T) {
	t.Parallel()
	template, err := os.ReadFile("../cmd/aster/templates/main.aster.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	examples := docExamples(t, "../site/book/src/learn/first-program.md")
	if len(examples) == 0 {
		t.Fatal("no program on the first page")
	}
	compareDoc(t, "the program that aster init writes", string(template), examples[0].code)
}

var htmlTag = regexp.MustCompile(`<[^>]*>`)

// homeCode returns the code in the homepage's <pre> with an id.
func homeCode(t *testing.T, id string) string {
	t.Helper()
	page, err := os.ReadFile("../site/index.html")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)<pre id="` + id + `"><code>(.*?)</code></pre>`).FindSubmatch(page)
	if m == nil {
		t.Fatalf("site/index.html has no <pre id=%q><code>", id)
	}
	return html.UnescapeString(htmlTag.ReplaceAllString(string(m[1]), ""))
}

// The homepage's example, with what it leaves out, does what its comments say.
func TestHomepageExample(t *testing.T) {
	t.Parallel()
	code := `import "std/io"

struct Ticket {
    seat: i32,
}

fn show(ticket: Ticket) {
    io.println(ticket)
}

fn move_back(inout ticket: Ticket) {
    ticket.seat += 10
}

` + homeCode(t, "example")
	output := "Ticket { seat: 22 }\nchecked in\n"
	checkDocExample(t, docExample{docBlock: docBlock{info: "rust", code: code}, output: &output})

	again := strings.TrimSuffix(code, "}\n") + "    show(ticket)\n}\n"
	root := writeProject(t, map[string]string{"hello/aster.pkg": `name = "hello"`, "hello/main.aster": again})
	opts := packageOptions(t)
	opts.Output = filepath.Join(root, "app")
	if _, err := driver.BuildProject(root, "hello", opts); err == nil || !strings.Contains(err.Error(), "use of moved value") {
		t.Errorf("using the ticket after check_in: got %v, want an error about a moved value", err)
	}
}

// The code that the homepage compares works in each of the three languages.
func TestHomepageLongest(t *testing.T) {
	t.Parallel()
	const want = "Ada\n"
	t.Run("aster", func(t *testing.T) {
		code := "import \"std/io\"\n\n" + homeCode(t, "longest-aster") + `
fn main() {
    var ada = Player { name: "Ada" }
    award(inout ada, 42)
    let grace = Player { name: "Grace", points: 30 }
    io.println(leader(sink ada, sink grace))
}
`
		output := want
		checkDocExample(t, docExample{docBlock: docBlock{info: "rust", code: code}, output: &output})
	})
	run := func(t *testing.T, args ...string) {
		t.Helper()
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if args[0] != "rustc" {
			compareDoc(t, "what the program prints", string(out), want)
		}
	}
	t.Run("go", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "main.go")
		writeFile(t, file, "package main\n\nimport \"fmt\"\n\n"+homeCode(t, "longest-go")+`
func main() {
	ada := &Player{name: "Ada"}
	award(ada, 42)
	grace := &Player{name: "Grace", points: 30}
	fmt.Println(leader(ada, grace))
}
`)
		run(t, "go", "run", file)
	})
	t.Run("rust", func(t *testing.T) {
		if _, err := exec.LookPath("rustc"); err != nil {
			t.Skip("no rustc on PATH")
		}
		dir := t.TempDir()
		file, program := filepath.Join(dir, "main.rs"), filepath.Join(dir, "main")
		writeFile(t, file, homeCode(t, "longest-rust")+`
fn main() {
    let mut ada = Player { name: "Ada", points: 0 };
    award(&mut ada, 42);
    let grace = Player { name: "Grace", points: 30 };
    println!("{}", leader(ada, grace));
}
`)
		run(t, "rustc", "-o", program, file)
		run(t, program)
	})
}
