package conjure

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

// The name of a command is often not the name of its package: rg is in ripgrep,
// and the package named bat has no command bat on Ubuntu. Homebrew and Ubuntu
// can both say which package has a command, so they are asked that first.

// commandNotFound is where Ubuntu and Debian keep the program that knows it.
const commandNotFound = "/usr/lib/command-not-found"

var (
	brewInstall = regexp.MustCompile(`\bbrew install ([A-Za-z0-9][A-Za-z0-9._@+/-]*)`)
	brewBullet  = regexp.MustCompile(`^\s*\* ([A-Za-z0-9][A-Za-z0-9._@+/-]*)\s*$`)
	aptInstall  = regexp.MustCompile(`\bapt +install +([a-z0-9][a-z0-9.+-]+)`)
	snapInstall = regexp.MustCompile(`\bsnap install +([a-z0-9][a-z0-9-]+)`)
)

// brew asks which formula has the command, and else for a package of the name.
func (f Finder) brew(ctx context.Context, name string) (*Package, error) {
	// It prints how to install what is not installed, and nothing when it knows
	// no formula. An old Homebrew does not have it at all.
	out, _ := f.Exec(ctx, "brew", "which-formula", "--explain", name)
	var found []string
	for _, l := range lines(out) {
		if m := brewBullet.FindStringSubmatch(l); m != nil {
			found = append(found, m[1])
		} else if m := brewInstall.FindStringSubmatch(l); m != nil {
			found = append(found, m[1])
		}
	}
	if len(found) == 0 {
		return f.brewNamed(ctx, name)
	}
	id := best(found, name)
	p := &Package{Name: id, Publisher: "Homebrew", Install: "brew install " + id}
	if named, err := f.brewNamed(ctx, id); err == nil && named != nil {
		p.Publisher, p.About = named.Publisher, named.About
	}
	return p, nil
}

// apt asks Ubuntu's command-not-found, which knows the commands of every
// package. Without it only the names of packages can be looked up.
func (f Finder) apt(ctx context.Context, name string) (*Package, error) {
	if !f.Look(commandNotFound) {
		return f.aptCache(ctx, name)
	}
	// It writes to standard error and ends with 127. name is a valid command
	// name, and reaches the shell only as an argument.
	out, _ := f.Exec(ctx, "sh", "-c", `LC_ALL=C `+commandNotFound+` --no-failure-msg -- "$1" 2>&1`, "sh", name)
	// "did you mean" lists other commands: those are not this one.
	if !strings.Contains(out, "can be installed with:") {
		return nil, nil
	}
	var found, snaps []string
	for _, l := range lines(out) {
		if m := aptInstall.FindStringSubmatch(l); m != nil {
			found = append(found, m[1])
		} else if m := snapInstall.FindStringSubmatch(l); m != nil {
			snaps = append(snaps, m[1])
		}
	}
	if len(found) == 0 {
		if len(snaps) == 0 {
			return nil, nil
		}
		id := best(snaps, name)
		return &Package{Name: id, Publisher: "the Snap Store", Install: "sudo snap install " + id}, nil
	}
	id := best(found, name)
	p := &Package{Name: id, Publisher: "your package sources", Install: "sudo apt install " + id}
	if shown, err := f.aptCache(ctx, id); err == nil && shown != nil {
		p.Publisher, p.About = shown.Publisher, shown.About
	}
	return p, nil
}

// best prefers the package that is named like the command.
func best(found []string, name string) string {
	if slices.Contains(found, name) {
		return name
	}
	return found[0]
}
