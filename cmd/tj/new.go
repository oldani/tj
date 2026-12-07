package main

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"
)

//go:embed all:template
var templates embed.FS

// Paths left out of --api-only projects.
var spaOnly = []string{"web", "package.json.tmpl", "vite.config.ts", "tsconfig.json", ".oxlintrc.json", ".oxfmtrc.json"}

type project struct {
	Module    string
	Name      string // binary name: last segment of the module path
	DBName    string
	TJVersion string
	Replace   string // local tj checkout (TJ_REPLACE), for developing tj itself
	APIOnly   bool
}

var validName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)

func cmdNew(args []string) error {
	var p project
	for _, a := range args {
		switch {
		case a == "--api-only" || a == "-api-only":
			p.APIOnly = true
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %s\nusage: tj new <module> [--api-only]", a)
		case p.Module == "":
			p.Module = a
		default:
			return errors.New("usage: tj new <module> [--api-only]")
		}
	}
	if p.Module == "" {
		return errors.New("usage: tj new <module> [--api-only]")
	}
	p.Name = path.Base(p.Module)
	if !validName.MatchString(p.Name) {
		return fmt.Errorf("%q is not a usable binary name; the module path must end in letters, digits, - or _", p.Name)
	}
	p.DBName = strings.ReplaceAll(strings.ToLower(p.Name), "-", "_")

	p.TJVersion = cliVersion()
	if dir := os.Getenv("TJ_REPLACE"); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		p.Replace, p.TJVersion = abs, "v0.0.0"
	} else if p.TJVersion == "(devel)" {
		return errors.New("this tj was built from source without a version; set TJ_REPLACE=/path/to/tj to use that checkout")
	}

	dir := p.Name
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("%s already exists", dir)
	}
	step("Creating %s in ./%s", p.Module, dir)
	if err := render(dir, p); err != nil {
		return err
	}
	if err := writeEnv(dir); err != nil {
		return err
	}

	in := func(name string, args ...string) error {
		step("%s %s", name, strings.Join(args, " "))
		cmd := cmdIn(dir, name, args...)
		return cmd.Run()
	}
	if err := in("git", "init", "-q"); err != nil {
		return err
	}
	if err := in("go", "mod", "tidy"); err != nil {
		return err
	}
	if !p.APIOnly {
		if err := in("npm", "install", "--no-fund", "--no-audit"); err != nil {
			return err
		}
	}

	services := "Go and Vite"
	if p.APIOnly {
		services = "Go"
	}
	fmt.Printf(`
Done. Next:

  cd %s
  tj dev               # starts Postgres (Docker) and %s
  tj migrate up        # in another terminal, once the database is up
`, dir, services)
	if p.APIOnly {
		fmt.Println("  tj users:set-password you@example.com")
	} else {
		fmt.Println("  open http://localhost:5173")
	}
	return nil
}

// render writes the embedded templates into dir. Files ending in .tmpl are
// executed with [[ ]] delimiters; everything else is copied as is.
func render(dir string, p project) error {
	return fs.WalkDir(templates, "template", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(name, "template"), "/")
		if rel == "" {
			return nil
		}
		if p.APIOnly && isSPAOnly(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		out := filepath.Join(dir, filepath.FromSlash(outputName(rel)))
		if d.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		data, err := templates.ReadFile(name)
		if err != nil {
			return err
		}
		if strings.HasSuffix(rel, ".tmpl") {
			t, err := template.New(rel).Delims("[[", "]]").Option("missingkey=error").Parse(string(data))
			if err != nil {
				return err
			}
			var buf bytes.Buffer
			if err := t.Execute(&buf, p); err != nil {
				return err
			}
			data = buf.Bytes()
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, data, 0o644)
	})
}

func isSPAOnly(rel string) bool {
	first, _, _ := strings.Cut(rel, "/")
	for _, s := range spaOnly {
		if first == s {
			return true
		}
	}
	return false
}

func outputName(rel string) string {
	rel = strings.TrimSuffix(rel, ".tmpl")
	dir, base := path.Split(rel)
	if strings.HasPrefix(base, "_") {
		base = "." + base[1:] // _gitignore → .gitignore
	}
	return dir + base
}

// writeEnv copies .env.example to .env with a fresh SECRET_KEY.
func writeEnv(dir string) error {
	example, err := os.ReadFile(filepath.Join(dir, ".env.example"))
	if err != nil {
		return err
	}
	key := make([]byte, 48)
	_, _ = rand.Read(key)
	env := strings.Replace(string(example), "SECRET_KEY=\n", "SECRET_KEY="+base64.RawURLEncoding.EncodeToString(key)+"\n", 1)
	return os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o600)
}

func step(format string, args ...any) {
	fmt.Printf("\033[1;36m›\033[0m "+format+"\n", args...)
}
