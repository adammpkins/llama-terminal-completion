package checkpoint

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Git may convert line endings between the working tree and its objects
// (core.autocrlf, .gitattributes), so a file that comes back out of a
// checkpoint can differ from the one that went in. Each checkpoint therefore
// records which files were stored byte for byte. Most files of a repository
// agree on that, so only the exceptions are listed.

const (
	endingsRaw       = "endings: raw"       // stored byte for byte unless listed
	endingsConverted = "endings: converted" // converted unless listed
)

// rawFiles compares every regular file in the index at indexPath with the
// size git stored for it. true means the stored bytes are the file's bytes.
// ok is false when git is too old to say (before 2.38).
func rawFiles(topLevel, indexPath string) (raw map[string]bool, ok bool) {
	out, err := execGitEnvFunc(topLevel, []string{"GIT_INDEX_FILE=" + indexPath},
		"ls-files", "-z", "--format=%(objectsize) %(path)")
	if err != nil {
		return nil, false
	}
	raw = make(map[string]bool)
	for _, entry := range strings.Split(out, "\x00") {
		sizeText, path, found := strings.Cut(entry, " ")
		size, err := strconv.ParseInt(sizeText, 10, 64)
		if !found || err != nil {
			continue // a submodule has no size
		}
		info, err := os.Lstat(filepath.Join(topLevel, filepath.FromSlash(path)))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		raw[path] = info.Size() == size
	}
	return raw, true
}

// endingsNote renders raw for a checkpoint's commit message.
func endingsNote(raw map[string]bool) string {
	n := 0
	for _, r := range raw {
		if r {
			n++
		}
	}
	mostly := n*2 >= len(raw)
	head := endingsConverted
	if mostly {
		head = endingsRaw
	}
	lines := []string{head}
	for path, r := range raw {
		if r != mostly {
			lines = append(lines, strconv.QuoteToASCII(path))
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// parseEndings reads what endingsNote wrote. ok is false for a checkpoint
// without the note, such as one made by an older version.
func parseEndings(message string) (mostly bool, except map[string]bool, ok bool) {
	except = make(map[string]bool)
	for _, line := range strings.Split(message, "\n") {
		switch {
		case line == endingsRaw || line == endingsConverted:
			mostly, ok = line == endingsRaw, true
		case ok:
			if path, err := strconv.Unquote(line); err == nil {
				except[path] = true
			}
		}
	}
	return mostly, except, ok
}

// restoreEndings gives every file the line endings it had when the
// checkpoint was made. indexPath is the index the restore just wrote.
func restoreEndings(topLevel, indexPath, commitHash string) error {
	message, err := execGitFunc(topLevel, "cat-file", "commit", commitHash)
	if err != nil {
		return err
	}
	mostly, except, ok := parseEndings(message)
	if !ok {
		return nil
	}
	now, ok := rawFiles(topLevel, indexPath)
	if !ok {
		return nil
	}
	for path, isRaw := range now {
		wantRaw := mostly != except[path]
		if isRaw == wantRaw {
			continue
		}
		if err := convertEndings(filepath.Join(topLevel, filepath.FromSlash(path)), wantRaw); err != nil {
			return err
		}
	}
	return nil
}

// convertEndings rewrites one text file with Unix (toLF) or Windows line
// endings. A binary file, or one that mixes both, is left alone.
func convertEndings(path string, toLF bool) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	data, err := readFileFunc(path)
	if err != nil {
		return err
	}
	lf, crlf := bytes.Count(data, []byte("\n")), bytes.Count(data, []byte("\r\n"))
	if bytes.IndexByte(data, 0) >= 0 {
		return nil
	}
	var out []byte
	switch {
	case toLF && crlf > 0 && crlf == lf:
		out = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	case !toLF && crlf == 0 && lf > 0:
		out = bytes.ReplaceAll(data, []byte("\n"), []byte("\r\n"))
	default:
		return nil
	}
	return writeFileFunc(path, out, info.Mode().Perm())
}
