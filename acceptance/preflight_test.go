// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rogpeppe/go-internal/txtar"
)

var (
	// scenarioFile matches the only names a file in scenarioDir may have.
	// The name without its extension is the subtest's name, which the merge
	// gate and the builders' -run pattern read.
	scenarioFile = regexp.MustCompile(`^[a-z0-9-]+\.txtar$`)

	// commandName matches a script command's name written out. A name that
	// comes from a variable is one the preflight cannot read.
	commandName = regexp.MustCompile(`^[a-z0-9]+$`)

	// variableName matches a variable's name written out.
	variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	// writtenCode matches an exit code written out.
	writtenCode = regexp.MustCompile(`^[0-9]+$`)

	// namedBackground matches the last word of a line that testscript's exec
	// would run in the background under a name.
	namedBackground = regexp.MustCompile(`^&.+&$`)

	// helperCopy matches the only line that may name helpersVariable: an
	// unconditional copy of one shared helper, SOURCE, to a NAME in the work
	// directory itself.
	helperCopy = regexp.MustCompile(`^cp \$SCENARIO_HELPERS/([A-Za-z0-9_-][A-Za-z0-9._-]*) ([A-Za-z0-9_-][A-Za-z0-9._-]*)$`)
)

// helpersVariable is the variable that names helpersDir in a scenario.
const helpersVariable = "SCENARIO_HELPERS"

// otherVolumeCondition asks setup for Windows scratch on a different volume.
const otherVolumeCondition = "other-volume"

// anyValue stands, in a word of a script line, for the value of a variable,
// which nothing can tell before the scenario runs.
const anyValue = "\x00"

// scenario is what the preflight keeps of one scenario for the commands that
// run it.
type scenario struct {
	stdin       bool     // it has a stdin line, so a varve line may have input waiting
	env         []string // the variables it sets that reachesVarve admits
	tools       []string // required executables before a definite skip on this OS
	otherVolume bool
}

// checkScenarioFiles fails on any entry of dir that is not a scenario file
// with a permitted name, and on any scenario checkScenario refuses. It
// returns what checkScenario kept of each scenario, by the scenario's name.
// testscript would skip a misnamed entry without a word, and a scenario that
// never runs looks the same as one that passes.
func checkScenarioFiles(dir string) (map[string]scenario, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	scenarios := make(map[string]scenario)
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() || !scenarioFile.MatchString(entry.Name()) {
			return nil, fmt.Errorf("%s: a scenario is one file named <name>.txtar, where <name> has only lowercase letters, digits and '-'", path)
		}

		kept, err := checkScenario(path)
		if err != nil {
			return nil, err
		}
		scenarios[strings.TrimSuffix(entry.Name(), ".txtar")] = kept
	}

	return scenarios, nil
}

// checkScenario reads the scenario at path before testscript does and refuses
// one that could pass without testing the binary, or write outside its work
// directory:
//
//   - a file whose name leaves the work directory, which testscript would
//     write before the scenario is isolated;
//   - "stop", which ends a scenario as passed before its assertions;
//   - "exec varve", which runs whatever varve is on PATH, and "exec" of a
//     program whose name a variable completes, which may be that varve;
//   - "! exists", which takes a dangling symbolic link for nothing;
//   - no "varve" command that runs to its end whatever the conditions.
//
// It admits helpersVariable only in one block of lines, each exactly
// "cp $SCENARIO_HELPERS/SOURCE NAME", that comes before any other command
// and ends in a blank line. It refuses a NAME copied twice or that is also a
// file or folder of the archive, so that what runs is the helper the line
// names, and any other mention of the variable, in the script or in a file.
//
// It also refuses a misuse of a command the harness adds, which would
// otherwise fail the scenario only when its line runs, and a line that
// splitLine cannot read as its writer surely meant it.
//
// It reads commands as written. A program that a scenario starts through a
// shell or another program is not seen here.
func checkScenario(path string) (scenario, error) {
	archive, err := txtar.ParseFile(path)
	if err != nil {
		return scenario{}, err
	}

	for _, file := range archive.Files {
		// testscript expands variables in a file's name.
		if strings.Contains(file.Name, "$") || !filepath.IsLocal(file.Name) {
			return scenario{}, fmt.Errorf("%s: file %q: a scenario's file is named by a path inside its work directory, without variables", path, file.Name)
		}
		if mentionsHelpers(string(file.Data)) {
			return scenario{}, fmt.Errorf("%s: file %q: only the block of copies at the top of the script names $%s", path, file.Name, helpersVariable)
		}
	}

	var check preflight
	for i, text := range strings.Split(string(archive.Comment), "\n") {
		if problem := check.line(text); problem != "" {
			return scenario{}, fmt.Errorf("%s:%d: %s", path, i+1, problem)
		}
	}
	if !check.runsVarve {
		return scenario{}, fmt.Errorf("%s: a scenario must run the varve command on a line with no [condition], no final & and no last word that a variable could make &", path)
	}

	for _, file := range archive.Files {
		top, _, _ := strings.Cut(filepath.ToSlash(filepath.Clean(file.Name)), "/")
		if copiedDestination(check.helpers, top, runtime.GOOS) {
			return scenario{}, fmt.Errorf("%s: %s is copied from $%s and is a file or folder of the scenario too: keep one", path, top, helpersVariable)
		}
	}

	return check.kept, nil
}

// mentionsHelpers recognizes the variable in any case, as Windows does.
func mentionsHelpers(text string) bool {
	return strings.Contains(strings.ToUpper(text), helpersVariable)
}

// copiedDestination reports whether name aliases an earlier copy destination.
func copiedDestination(destinations []string, name, goos string) bool {
	if goos == "windows" || goos == "darwin" {
		return slices.ContainsFunc(destinations, func(dest string) bool { return strings.EqualFold(dest, name) })
	}

	return slices.Contains(destinations, name)
}

// copyBlock is where checkScenario is in a script with respect to its block
// of copies from helpersVariable.
type copyBlock int

const (
	copiesAhead copyBlock = iota // no command yet: the block may start here
	copiesOpen                   // the lines above are the block's
	copiesDone                   // the block, if there is one, has ended
)

// preflight is what checkScenario has read of a scenario's script so far.
type preflight struct {
	kept       scenario
	copies     copyBlock
	helpers    []string // the NAMEs the block of copies has copied to
	runsVarve  bool     // a line runs varve to its end whatever the conditions
	background bool     // a line above starts a varve for interrupt
	exits      bool     // the last line read leaves an exit code for status
	conditions []string // the [condition]s of the last line read
	skips      bool     // an earlier line unconditionally skips on this OS
}

// line reads the next line of the script and returns what is wrong with it,
// or "" when nothing is.
func (p *preflight) line(text string) string {
	line, err := parseLine(text)
	if err != nil {
		return err.Error()
	}
	if problem := p.copy(text, line); problem != "" {
		return problem
	}
	if line.name == "" && !line.rewritten {
		return ""
	}
	if line.rewritten || !commandName.MatchString(line.name) {
		return "write the command's name, and a [condition] or ! before it, out, without quotes or variables"
	}

	// status checks the line just above it, comments and blank lines apart.
	exits, conditions := p.exits, p.conditions
	p.exits, p.conditions = false, line.conditions

	p.keepRequiredTool(line)
	if slices.Contains(line.conditions, "["+otherVolumeCondition+"]") {
		p.kept.otherVolume = true
	}

	switch line.name {
	case "stop":
		return "stop is not allowed: it would pass the scenario before its assertions"

	case "exec":
		if len(line.args) > 0 {
			return checkProgram(line.args[0])
		}

	case "exists":
		if line.negated {
			return "use absent: ! exists takes a dangling symbolic link for nothing"
		}

	case "varve":
		return p.varve(line)

	case "interrupt":
		switch {
		case len(line.args) != 0:
			return "usage: interrupt"
		case !p.background:
			return "interrupt follows a varve line that ends in &"
		}
		p.exits = true

	case "status":
		switch {
		case line.negated || len(line.args) != 1 || !writtenCode.MatchString(line.args[0]):
			return "usage: status code, with the exit code written out as a number"
		case !exits:
			return "status is the next command after the varve or interrupt line whose exit code it checks"
		case !hasEach(line.conditions, conditions):
			return "status has every [condition] of the line it checks, so that it never runs where that line did not"
		}

	case "waitfor":
		if line.negated || len(line.args) != 2 || (line.args[0] != "file" && line.args[0] != "tcp") {
			return "usage: waitfor file path, or waitfor tcp host:port"
		}

	case "stdin":
		p.kept.stdin = true

	case "tee":
		if line.negated || len(line.args) != 1 {
			return "usage: tee host:port"
		}

	case "env":
		for _, arg := range line.args {
			// Without "=", env prints the variable.
			if name, _, sets := strings.Cut(arg, "="); sets {
				if problem := p.sets(name); problem != "" {
					return problem
				}
			}
		}

	case "capture":
		if line.negated || len(line.args) < 2 || len(line.args) > 3 {
			return "usage: capture NAME file [pattern]"
		}
		return p.sets(line.args[0])

	case "freeport":
		if line.negated || len(line.args) != 1 {
			return "usage: freeport NAME"
		}
		return p.sets(line.args[0])

	case "empty":
		if line.negated || len(line.args) != 1 {
			return "usage: empty file"
		}

	case "allocated":
		if line.negated || len(line.args) != 1 && (len(line.args) != 2 || line.args[0] != "-pattern") {
			return "usage: allocated [-pattern] PATH"
		}

	case "hardlink":
		if line.negated || len(line.args) != 2 {
			return "usage: hardlink OLD NEW"
		}

	case "fill":
		if line.negated || len(line.args) != 3 || !slices.Contains([]string{"zeros", "random", "hole"}, line.args[0]) || !writtenCode.MatchString(line.args[1]) {
			return "usage: fill zeros|random|hole N PATH, with N written out as a number of bytes"
		}

	case "sync":
		if line.negated || len(line.args) != 0 {
			return "usage: sync"
		}

	case "deny", "allow", "hold":
		if line.negated || len(line.args) != 1 {
			return "usage: " + line.name + " " + map[string]string{"deny": "FOLDER", "allow": "FOLDER", "hold": "FILE"}[line.name]
		}

	case "cmpvars":
		if line.negated || len(line.args) < 3 {
			return "usage: cmpvars file want NAME..."
		}
		for i, name := range line.args[2:] {
			switch {
			case !variableName.MatchString(name):
				return "write the variable's name out: letters, digits and _"
			case slices.Contains(line.args[2:2+i], name):
				return "cmpvars names each variable once"
			}
		}
	}

	return ""
}

// keepRequiredTool records direct calls before a definite platform skip,
// and the program that allocated calls on this system.
// Preflight still validates the rest of the script. Testscript evaluates
// dynamic conditions and missing-tool guards.
func (p *preflight) keepRequiredTool(line scriptLine) {
	if p.skips {
		return
	}

	platformOnly := true
	for _, condition := range line.conditions {
		label := strings.TrimSuffix(strings.TrimPrefix(condition, "["), "]")
		label, negated := strings.CutPrefix(label, "!")
		switch label {
		case "darwin", "linux", "windows":
			if (label == runtime.GOOS) == negated {
				return
			}
		default:
			platformOnly = false
		}
	}

	if line.name == "skip" && !line.negated && len(line.args) <= 1 && platformOnly {
		p.skips = true
	}
	var tool string
	switch {
	case line.name == "exec" && len(line.args) > 0:
		tool = line.args[0]
	case line.name == "allocated":
		tool = allocationTool
	}
	switch tool {
	case "jq", "python3", "sh":
		if !slices.Contains(p.kept.tools, tool) {
			p.kept.tools = append(p.kept.tools, tool)
		}
	}
}

// copy reads a line for the block of copies from helpersVariable, which is
// the only place a line may name it.
func (p *preflight) copy(text string, line scriptLine) string {
	copied := helperCopy.FindStringSubmatch(text)

	switch {
	case copied != nil && p.copies == copiesDone:
		return "copy a shared helper only in the block of copies before any other command"
	case copied != nil && copiedDestination(p.helpers, copied[2], runtime.GOOS):
		return fmt.Sprintf("%s is copied twice: copy each helper once", copied[2])
	case copied != nil:
		p.copies = copiesOpen
		p.helpers = append(p.helpers, copied[2])
	case mentionsHelpers(text):
		return "name $" + helpersVariable + " only in a line cp $" + helpersVariable + "/SOURCE NAME, with no [condition] or !, where NAME has no directory"
	case p.copies == copiesOpen && text != "":
		return "end the block of copies with a blank line"
	case p.copies == copiesOpen || line.name != "" || line.rewritten:
		p.copies = copiesDone
	}

	return ""
}

// varve reads a varve line, which runs the binary to its end unless its last
// word is "&".
func (p *preflight) varve(line scriptLine) string {
	last := ""
	if len(line.args) > 0 {
		last = line.args[len(line.args)-1]
	}

	switch {
	case namedBackground.MatchString(last):
		return "a varve in the background has no name: end the line in &"
	case last == "&" && line.negated:
		return "the exit of a varve in the background is checked where it ends: write ! interrupt"
	case last == "&":
		p.background = true
	default:
		p.exits = true
		if len(line.conditions) == 0 && !mayBeBackground(last) {
			p.runsVarve = true
		}
	}

	return ""
}

// hasEach reports whether every condition of checked, the line that status
// checks, is a condition of the status line too.
func hasEach(status, checked []string) bool {
	for _, condition := range checked {
		if !slices.Contains(status, condition) {
			return false
		}
	}

	return true
}

// mayBeBackground reports whether last, the text of the last word of a varve
// line, may be "&" when the line runs: it has a variable and, besides,
// nothing or "&".
func mayBeBackground(last string) bool {
	written := strings.ReplaceAll(last, anyValue, "")

	return written != last && (written == "" || written == "&")
}

// checkProgram returns what is wrong with program, the first argument of an
// exec line, or "" when nothing is.
func checkProgram(program string) string {
	// Quotes can hide where a name ends, so a name that is varve as far as
	// its first white space is refused too.
	start := program
	if end := strings.IndexFunc(program, unicode.IsSpace); end >= 0 {
		start = program[:end]
	}

	switch {
	case strings.Contains(baseName(program), anyValue):
		return "write the name of the program that exec runs out, without variables: one could name a varve on PATH"
	case isVarve(program) || isVarve(start):
		return "run the binary with the varve command: exec varve runs whatever is on PATH"
	}

	return ""
}

// sets records that a line sets the variable name, and keeps the name when
// the scenario's varve processes get that variable.
func (p *preflight) sets(name string) string {
	switch {
	case !variableName.MatchString(name):
		return "write the variable's name out: letters, digits and _"
	case strings.EqualFold(name, "VARVE_BIN"):
		return "VARVE_BIN is the suite's: a scenario cannot choose the binary"
	}

	if reachesVarve(name) && !slices.Contains(p.kept.env, name) {
		p.kept.env = append(p.kept.env, name)
	}

	return ""
}

// scriptLine is one line of a scenario's script, read as it is written.
type scriptLine struct {
	conditions []string // the [condition]s that decide whether the line runs
	negated    bool     // "!" precedes the command
	name       string   // the command; empty on a blank or comment line
	rewritten  bool     // the command's name, or a word before it, has quotes or a variable
	args       []string // the text of the words after the command
}

// parseLine splits a script line into its command and arguments, as
// testscript would.
func parseLine(text string) (scriptLine, error) {
	var line scriptLine

	words, err := splitLine(text)
	if err != nil {
		return line, err
	}

	rest := words
	for len(rest) > 0 && strings.HasPrefix(rest[0].text, "[") && strings.HasSuffix(rest[0].text, "]") {
		line.conditions = append(line.conditions, rest[0].text)
		rest = rest[1:]
	}
	if len(rest) > 0 && rest[0].text == "!" {
		line.negated = true
		rest = rest[1:]
	}
	if len(rest) > 0 {
		line.name = rest[0].text
		rest = rest[1:]
	}

	line.rewritten = slices.ContainsFunc(words[:len(words)-len(rest)], func(read word) bool { return read.rewritten })
	for _, arg := range rest {
		line.args = append(line.args, arg.text)
	}

	return line, nil
}

// word is one word of a script line.
type word struct {
	text      string // the word as testscript expands it, with anyValue for each variable's value
	rewritten bool   // text is not the word as it is written: it has quotes or something to expand
}

// splitLine splits a script line into words by testscript's rules: a space,
// a tab or a carriage return ends a word and "#" ends the line, except
// inside single quotes, where two quotes stand for one and no variable is
// expanded.
//
// It refuses two spellings that testscript reads and a person may not: a "#"
// against the end of a word, and white space of another kind outside quotes,
// which does not end a word.
func splitLine(text string) ([]word, error) {
	var (
		words   []word
		current word
		plain   string // what follows current outside quotes, not yet expanded
		open    bool   // current has text, if only an empty pair of quotes
		quoting bool
	)

	// expand ends the part of current that is outside quotes.
	expand := func() {
		expanded := os.Expand(plain, func(string) string { return anyValue })
		if expanded != plain {
			current.rewritten = true
		}
		current.text += expanded
		plain = ""
	}

	for len(text) > 0 {
		char, size := utf8.DecodeRuneInString(text)
		rest := text[size:]

		switch {
		case quoting && strings.HasPrefix(text, "''"):
			current.text += "'"
			rest = text[2:]
		case char == '\'':
			expand()
			quoting = !quoting
			current.rewritten = true
			open = true
		case quoting:
			current.text += text[:size]
		case char == '#' && open:
			return nil, errors.New("put a space before the # of a comment, and quotes around a # that is not one")
		case char == '#':
			rest = ""
		case char == ' ' || char == '\t' || char == '\r':
			if open {
				expand()
				words = append(words, current)
			}
			current, open = word{}, false
		case unicode.IsSpace(char):
			return nil, errors.New("put quotes around white space that is not a space or a tab")
		default:
			plain += text[:size]
			open = true
		}

		text = rest
	}

	if quoting {
		return nil, errors.New("a quote is opened and not closed")
	}
	if open {
		expand()
		words = append(words, current)
	}

	return words, nil
}

// baseName returns program, the first argument of exec, without its
// directory.
func baseName(program string) string {
	// A scenario is written with "/", whatever the system it runs on.
	return program[strings.LastIndexAny(program, `/\`)+1:]
}

// isVarve reports whether program, the first argument of exec, names a varve
// binary in any directory.
func isVarve(program string) bool {
	return strings.TrimSuffix(strings.ToLower(baseName(program)), ".exe") == "varve"
}
