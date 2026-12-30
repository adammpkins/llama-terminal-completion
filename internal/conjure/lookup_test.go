package conjure

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestTypo(t *testing.T) {
	known := []string{"git", "grep", "ls", "npm", "docker", "python", "go", "gh", "csvsum", "shopt"}
	for in, want := range map[string]string{
		"gti": "git", "gitt": "git", "grpe": "grep", "dokcer": "docker", "pyhton": "python", "sl": "ls", "csvsm": "csvsum",
		"git": "", // not a typo: it is the program
		"wc":  "", "slug": "", "vat": "", "gx": "", "ab": "", "hours": "", "nmp2csv": "",
		"pxyon": "", "shout": "", "dicker": "docker", "doxker": "docker", "dofker": "docker", "dovker": "docker", "dolker": "", "dxker": "", "docke": "docker", "ddocker": "docker", "dockerr": "docker",
	} {
		if got := Typo(in, known); got != want {
			t.Errorf("Typo(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPrograms(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for _, f := range []string{filepath.Join(a, "One.EXE"), filepath.Join(a, "two.cmd"), filepath.Join(a, "notes.txt"), filepath.Join(b, "one.exe"), filepath.Join(b, "three")} {
		if err := os.WriteFile(f, nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	path := a + string(os.PathListSeparator) + b + string(os.PathListSeparator) + filepath.Join(a, "gone") + string(os.PathListSeparator)
	if got := programsIn(path, ".COM;.EXE;.CMD"); !reflect.DeepEqual(got, []string{"one", "two"}) {
		t.Errorf("Windows: %v", got)
	}
}

func TestPackages(t *testing.T) {
	const winget = "\r   - \r   \\ \rName              Id            Version Match         Source\r\n" +
		"-------------------------------------------------------------\r\n" +
		"jq by jqlang      jqlang.jq     1.7.1   Command: jq   winget\r\n" +
		"jq Tools          Some.JqTools  2.0     Command: jq   winget\r\n"
	const wingetShow = "Found jq [jqlang.jq]\r\nVersion: 1.7.1\r\nPublisher: jqlang\r\nPublisher Url: https://github.com/jqlang\r\nDescription: x\r\n"
	const brew = `{"formulae":[{"name":"jq","full_name":"jq","desc":"Lightweight JSON processor","homepage":"https://jqlang.github.io/jq/","tap":"homebrew/core"}],"casks":[]}`
	const apt = "Package: jq\nVersion: 1.7\nMaintainer: Ubuntu Developers <x@y>\nDescription-en: lightweight JSON processor\n more\n\nPackage: jq\nVersion: 1.6\n"

	for _, tc := range []struct {
		name, manager string
		out           map[string]string // first two words to output
		want          *Package
		calls         int
	}{
		{"winget", "winget", map[string]string{"winget search": winget, "winget show": wingetShow}, &Package{Name: "jq by jqlang", Publisher: "jqlang", Install: "winget install --id jqlang.jq --exact"}, 2},
		{"brew", "brew", map[string]string{"brew info": brew}, &Package{Name: "jq", Publisher: "homebrew/core", About: "Lightweight JSON processor", Install: "brew install jq"}, 1},
		{"apt", "apt-cache", map[string]string{"apt-cache show": apt}, &Package{Name: "jq", Publisher: "Ubuntu Developers", About: "lightweight JSON processor", Install: "sudo apt install jq"}, 1},
		{"nothing found", "winget", map[string]string{"winget search": "No package found matching input criteria.\r\n"}, nil, 1},
		{"no manager", "", nil, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			f := Finder{
				Look: func(p string) bool { return p == tc.manager },
				Exec: func(_ context.Context, name string, args ...string) (string, error) {
					calls++
					for _, a := range args {
						if a == "install" || a == "--accept-source-agreements" {
							t.Errorf("ran %s %v", name, args)
						}
					}
					if name == "winget" && args[0] == "search" && !reflect.DeepEqual(args, []string{"search", "--command", "jq", "--exact", "--source", "winget", "--disable-interactivity"}) {
						t.Errorf("args %q", args)
					}
					out, ok := tc.out[name+" "+args[0]]
					if !ok {
						return "", errors.New("unexpected " + name + " " + args[0])
					}
					return out, nil
				},
			}
			got, err := f.Package(context.Background(), "jq")
			if err != nil || !reflect.DeepEqual(got, tc.want) || calls != tc.calls {
				t.Errorf("%+v, %v after %d calls; want %+v", got, err, calls, tc.want)
			}
		})
	}
	fails := Finder{Look: func(p string) bool { return p == "winget" }, Exec: func(context.Context, string, ...string) (string, error) { return "", errors.New("no network") }}
	if p, err := fails.Package(context.Background(), "jq"); p != nil || err == nil {
		t.Errorf("a failed search must say so: %v %v", p, err)
	}
	if p, err := fails.Package(context.Background(), "--evil"); p != nil || err == nil {
		t.Errorf("a bad name must never reach a program: %v %v", p, err)
	}
}
