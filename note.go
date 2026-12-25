package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Each dictation is a file. Its name tells when and on which computer it was made, so files
// from several computers can share a folder.

// machine is this computer. The id tells computers with the same name apart.
type machine struct{ name, id string }

var notInNames = regexp.MustCompile(`[\\/:*?"<>|#^\[\]{}\x00-\x1f]+`) // some only in Obsidian

func thisMachine(dataDir string) machine {
	name, _ := os.Hostname()
	name = strings.Trim(notInNames.ReplaceAllString(name, "-"), " .-")
	if name == "" {
		name = "computer"
	}
	secret := systemID()
	if secret == "" { // the next best thing: something random that stays
		path := filepath.Join(dataDir, "machine-id")
		data, err := os.ReadFile(path)
		if err != nil {
			data = []byte(name + time.Now().String())
			_ = os.WriteFile(path, data, 0o600)
		}
		secret = string(data)
	}
	// A hash, because the system's own id should not get into files that are shared.
	sum := sha256.Sum256([]byte(appName + " " + secret))
	return machine{name, hex.EncodeToString(sum[:])[:6]}
}

const defaultHistoryName = "{date} {time} {machine}-{id}"

const (
	nameDate, nameTime = "2006-01-02", "15.04.05" // no colon: Windows and Obsidian forbid it
	noteTime           = "2006-01-02T15:04:05"
)

var placeholder = regexp.MustCompile(`\{[^{}]*\}`)

// completeName adds what a pattern lacks to keep files apart.
func completeName(pattern string) string {
	pattern = strings.TrimSpace(strings.ReplaceAll(pattern, `\`, "/"))
	folder, name := "", pattern
	if i := strings.LastIndex(pattern, "/"); i >= 0 {
		folder, name = pattern[:i+1], pattern[i+1:]
	}
	for _, needed := range []string{"{date}", "{time}", "{id}"} {
		if strings.Contains(name, needed) {
			continue
		}
		if needed == "{id}" && strings.HasSuffix(name, "{machine}") {
			name += "-"
		} else if name != "" {
			name += " "
		}
		name += needed
	}
	return folder + name
}

// noteName is the path of a file inside the history folder, without its ending.
func noteName(pattern string, t time.Time, m machine) string {
	return placeholder.ReplaceAllStringFunc(pattern, func(p string) string {
		switch p {
		case "{date}":
			return t.Format(nameDate)
		case "{time}":
			return t.Format(nameTime)
		case "{year}":
			return t.Format("2006")
		case "{month}":
			return t.Format("01")
		case "{day}":
			return t.Format("02")
		case "{machine}":
			return m.name
		case "{id}":
			return m.id
		}
		return p
	})
}

func checkName(pattern string) error {
	for _, p := range placeholder.FindAllString(pattern, -1) {
		if noteName(p, time.Now(), machine{"x", "x"}) == p {
			return fmt.Errorf("file names: %s is not one of {date}, {time}, {machine}, {id}, {year}, {month}, {day}", p)
		}
	}
	sample, m := time.Date(2026, 11, 22, 13, 14, 15, 0, time.Local), machine{"HOME", "a3f9c1"}
	name := noteName(pattern, sample, m)
	if len(name) > 150 {
		return errors.New("file names: too long")
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || strings.Trim(part, " .") != part {
			return errors.New("file names: a folder or file name can't be empty, or start or end with a space or dot")
		}
		if bad := notInNames.FindString(part); bad != "" {
			return fmt.Errorf("file names: %q can't be used", bad)
		}
	}
	got, ok := parseName(filepath.Base(filepath.FromSlash(name)), "another pattern", m.id) // it may change later
	if !ok || got.id != m.id || !got.time.Equal(sample) {
		return errors.New("file names: put a space or dash between {date}, {time} and {id}")
	}
	return nil
}

// nameParts is what a file name tells about a dictation.
type nameParts struct {
	time        time.Time
	machine, id string
	copy        int // more than one in the same second
}

var (
	copyNumber = regexp.MustCompile(` \((\d+)\)$`)
	dateInName = regexp.MustCompile(`(?:^|[^0-9])(\d{4}-\d{2}-\d{2})(?:[^0-9]|$)`)
	timeInName = regexp.MustCompile(`(?:^|[^0-9])(\d{2}\.\d{2}\.\d{2})(?:[^0-9]|$)`)
	idInName   = regexp.MustCompile(`^[0-9a-f]{6}$`)
)

// parseName recognizes the app's files by their name. The pattern is the one in use now, which
// also tells where the computer's name is. Files named by an older pattern are found too: there,
// own is the id to look for first, because a computer's name can contain something like an id.
func parseName(name, pattern, own string) (p nameParts, ok bool) {
	p.copy = 1
	if m := copyNumber.FindStringSubmatch(name); m != nil {
		p.copy, _ = strconv.Atoi(m[1])
		name = strings.TrimSuffix(name, m[0])
	}
	find := func(r *regexp.Regexp) string {
		if m := r.FindStringSubmatch(name); m != nil {
			return m[1]
		}
		return ""
	}
	date, clock := find(dateInName), find(timeInName)
	for _, word := range strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if idInName.MatchString(word) && p.id != own {
			p.id = word
		}
	}
	r := namePattern(pattern)
	if m := r.FindStringSubmatch(name); m != nil && r.SubexpIndex("id") > 0 {
		p.id = m[r.SubexpIndex("id")]
		if i := r.SubexpIndex("machine"); i > 0 {
			p.machine = m[i]
		}
	}
	t, err := time.ParseInLocation(nameDate+" "+nameTime, date+" "+clock, time.Local)
	p.time = t
	return p, err == nil && p.id != ""
}

// namePattern matches names made from a pattern, with groups for the computer's name and id.
func namePattern(pattern string) *regexp.Regexp {
	name := pattern[strings.LastIndex(pattern, "/")+1:]
	var b strings.Builder
	at, seen := 0, map[string]bool{}
	for _, i := range placeholder.FindAllStringIndex(name, -1) {
		b.WriteString(regexp.QuoteMeta(name[at:i[0]]))
		at = i[1]
		what := name[i[0]:i[1]]
		switch {
		case what == "{machine}" && !seen[what]:
			b.WriteString("(?P<machine>.+?)")
		case what == "{id}" && !seen[what]:
			b.WriteString("(?P<id>[0-9a-f]{6})")
		case what == "{machine}" || what == "{id}":
			b.WriteString(".+?")
		default:
			b.WriteString(`[\d.-]+`)
		}
		seen[what] = true
	}
	return regexp.MustCompile("^" + b.String() + regexp.QuoteMeta(name[at:]) + "$")
}

// noteContent is a whole file. Markdown files start with properties that Obsidian shows.
func noteContent(format, text string, t time.Time, m machine) []byte {
	if format != "md" {
		return []byte(text + "\n")
	}
	name, _ := json.Marshal(m.name) // the quotes keep names such as "1e5" or "no" texts
	return fmt.Appendf(nil, "---\ncreated: %s\nmachine: %s\nmachine_id: \"%s\"\ntags:\n  - voice2text\n---\n%s\n",
		t.Format(noteTime), name, m.id, text)
}

// readNote splits a Markdown file into its properties and text. Obsidian may have rewritten them.
func readNote(data string) (properties map[string]string, text string) {
	data = strings.ReplaceAll(strings.TrimPrefix(data, "\ufeff"), "\r\n", "\n")
	rest, ok := strings.CutPrefix(data, "---\n")
	if !ok {
		return nil, data
	}
	head, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		if head, ok = strings.CutSuffix(strings.TrimRight(rest, "\n "), "\n---"); !ok {
			return nil, data
		}
	}
	properties = map[string]string{}
	for line := range strings.Lines(head) {
		if key, value, ok := strings.Cut(line, ":"); ok && !strings.HasPrefix(line, " ") {
			value = strings.TrimSpace(value)
			if unquoted, err := strconv.Unquote(value); err == nil {
				value = unquoted
			} else {
				value = strings.Trim(value, `'"`)
			}
			properties[key] = value
		}
	}
	return properties, body
}

func parseNoteTime(s string) (time.Time, bool) {
	for _, layout := range []string{noteTime, "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, true
		}
	}
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}
