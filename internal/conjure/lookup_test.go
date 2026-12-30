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
		{"brew", "brew", map[string]string{"brew info": brew}, &Package{Name: "jq", Publisher: "homebrew/core", About: "Lightweight JSON processor", Install: "brew install jq", Guess: true}, 2},
		{"apt", "apt-cache", map[string]string{"apt-cache show": apt}, &Package{Name: "jq", Publisher: "Ubuntu Developers", About: "lightweight JSON processor", Install: "sudo apt install jq", Guess: true}, 1},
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
					if !ok && args[0] == "which-formula" {
						return "", errors.New("unknown command")
					}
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

// The output of Ubuntu 26.04 and of Homebrew's which-formula --explain.
func TestPackageOfACommand(t *testing.T) {
	const rg = "Command 'rg' not found, but can be installed with:\nsudo snap install ripgrep  # version 12.1.0, or\nsudo apt  install ripgrep  # version 15.1.0-1ubuntu1\nSee 'snap info ripgrep' for additional versions.\n"
	for _, tc := range []struct {
		name, manager, command, out, want string
	}{
		{"apt, another name", "apt-cache", "rg", rg, "sudo apt install ripgrep"},
		{"apt, not the package of this name", "apt-cache", "bat", "Command 'bat' not found, but can be installed with:\nsudo apt install bacula-console-qt\n", "sudo apt install bacula-console-qt"},
		{"snap only", "apt-cache", "http", "Command 'http' not found, but can be installed with:\nsudo snap install http    # version 2.4.0\n", "sudo snap install http"},
		{"only a similar command", "apt-cache", "slug", "Command 'slug' not found, did you mean:\n  command 'plug' from deb mustang-plug (1.2-7)\nTry: sudo apt install <deb name>\n", ""},
		{"apt knows nothing", "apt-cache", "zzz", "", ""},
		{"brew, one formula", "brew", "rg", "rg is not installed. To install it with Homebrew, run:\n  brew install ripgrep\n", "brew install ripgrep"},
		{"brew, several", "brew", "vi", "vi is in these formulae:\n  * ex-vi\n  * vim\nTo install one, run `brew install <formula>`.\n", "brew install ex-vi"},
	} {
		f := Finder{
			Look: func(p string) bool { return p == tc.manager || p == commandNotFound && tc.manager == "apt-cache" },
			Exec: func(_ context.Context, name string, args ...string) (string, error) {
				if name == "sh" || args[0] == "which-formula" {
					if args[len(args)-1] != tc.command {
						t.Errorf("%s: asked %q", tc.name, args)
					}
					return tc.out, errors.New("exit status 127")
				}
				return "", errors.New("not found")
			},
		}
		p, err := f.Package(context.Background(), tc.command)
		got := ""
		if p != nil {
			got = p.Install
			if p.Guess {
				t.Errorf("%s: it has the command, this is no guess", tc.name)
			}
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: %q %v, want %q", tc.name, got, err, tc.want)
		}
	}
}
