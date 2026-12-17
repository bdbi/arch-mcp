package aurreview

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

type reference struct {
	file  string
	shell bool
}

type shellScan struct {
	versionFields map[string]string
	references    []reference
	downloadPipes []int
}

func shellFile(file File) bool {
	if slices.Contains([]string{".sh", ".bash", ".install"}, path.Ext(file.Path)) {
		return true
	}
	first, _, _ := strings.Cut(file.Text, "\n")
	if !strings.HasPrefix(first, "#!") {
		return false
	}
	words := strings.Fields(strings.TrimPrefix(first, "#!"))
	for _, word := range words {
		if isShell(path.Base(word)) {
			return true
		}
	}
	return false
}

func (report *Report) inspectAssignment(file string, assign *syntax.Assign, scan *shellScan) {
	if assign.Name == nil {
		return
	}
	key := assign.Name.Value
	line := int(assign.Pos().Line())
	value := literal(assign.Value)
	switch key {
	case "pkgbase", "pkgver", "pkgrel", "epoch":
		if value == "" || assign.Append || assign.Index != nil {
			delete(scan.versionFields, key)
			report.incomplete("PKGBUILD " + key + " is not a literal value")
			return
		}
		scan.versionFields[key] = value
	case "install":
		report.add("install_script", "review", file, line, "The recipe declares a package installation script.")
		if local := localReference(value); local != "" {
			scan.references = append(scan.references, reference{file: local, shell: true})
		} else {
			report.incomplete("PKGBUILD installation script could not be resolved statically")
		}
	default:
		report.inspectArray(file, key, assign, scan)
	}
}

func (report *Report) inspectArray(file, key string, assign *syntax.Assign, scan *shellScan) {
	arrayName, _, _ := strings.Cut(key, "_")
	isSource := arrayName == "source"
	isChecksum := slices.Contains([]string{"md5sums", "sha1sums", "sha224sums", "sha256sums", "sha384sums", "sha512sums", "b2sums"}, arrayName)
	if !isSource && !isChecksum {
		return
	}
	if assign.Array == nil {
		report.incomplete(fmt.Sprintf("PKGBUILD %s is not a literal array", key))
		return
	}
	for _, item := range assign.Array.Elems {
		word := literal(item.Value)
		if word == "" {
			report.incomplete(fmt.Sprintf("PKGBUILD %s contains a non-literal entry", key))
			continue
		}
		line := int(item.Pos().Line())
		if isChecksum && word == "SKIP" {
			report.add("checksum_skipped", "review", file, line, "The recipe skips a declared source checksum.")
		}
		if isSource {
			if _, ref, found := strings.Cut(word, "::"); found {
				word = ref
			}
			if mobileVCS(word) {
				report.add("moving_vcs_source", "review", file, line, "The VCS source is not pinned to a full commit.")
			}
			if local := localReference(word); local != "" && !strings.Contains(word, "://") {
				scan.references = append(scan.references, reference{file: local})
			}
		}
	}
}

func mobileVCS(source string) bool {
	protocol, _, _ := strings.Cut(source, "+")
	if !slices.Contains([]string{"git", "svn", "hg", "bzr", "fossil"}, protocol) && !strings.HasPrefix(source, "git://") {
		return false
	}
	_, fragment, _ := strings.Cut(source, "#")
	pin, pinned := strings.CutPrefix(fragment, "commit=")
	return !pinned || !objectID(strings.ToLower(pin))
}

func localReference(name string) string {
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, ":$*?[\\") || path.IsAbs(name) {
		return ""
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return ""
	}
	return clean
}

func literal(word *syntax.Word) string {
	if word == nil {
		return ""
	}
	var result strings.Builder
	for _, part := range word.Parts {
		switch part := part.(type) {
		case *syntax.Lit:
			if strings.Contains(part.Value, "\\") {
				return ""
			}
			result.WriteString(part.Value)
		case *syntax.SglQuoted:
			if part.Dollar {
				return ""
			}
			result.WriteString(part.Value)
		case *syntax.DblQuoted:
			if part.Dollar {
				return ""
			}
			for _, nested := range part.Parts {
				text, ok := nested.(*syntax.Lit)
				if !ok || strings.Contains(text.Value, "\\") {
					return ""
				}
				result.WriteString(text.Value)
			}
		default:
			return ""
		}
	}
	return result.String()
}

func isPipe(cmd *syntax.BinaryCmd) bool {
	return cmd.Op == syntax.Pipe || cmd.Op == syntax.PipeAll
}

func pipeEndpoint(stmt *syntax.Stmt, first bool) *syntax.Stmt {
	if binary, ok := stmt.Cmd.(*syntax.BinaryCmd); ok && isPipe(binary) {
		if first {
			return pipeEndpoint(binary.X, first)
		}
		return pipeEndpoint(binary.Y, first)
	}
	return stmt
}

func commandArgs(stmt *syntax.Stmt, descriptor string) []string {
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 {
		return nil
	}
	for _, redirect := range stmt.Redirs {
		if redirects(redirect, descriptor) {
			return nil
		}
	}
	var args []string
	for _, word := range call.Args {
		args = append(args, literal(word))
	}
	return args
}

func redirects(redirect *syntax.Redirect, descriptor string) bool {
	if redirect.N != nil {
		return redirect.N.Value == descriptor
	}
	switch redirect.Op {
	case syntax.RdrIn, syntax.RdrInOut, syntax.DplIn, syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
		return descriptor == "0"
	default:
		return descriptor == "1"
	}
}

func downloadToStdout(stmt *syntax.Stmt) bool {
	args := commandArgs(stmt, "1")
	if len(args) < 2 {
		return false
	}
	hasURL := false
	for _, arg := range args[1:] {
		hasURL = hasURL || strings.HasPrefix(arg, "http://") || strings.HasPrefix(arg, "https://")
	}
	if !hasURL {
		return false
	}
	switch path.Base(args[0]) {
	case "curl":
		return curlToStdout(args[1:])
	case "wget":
		return wgetDestination(args[1:]) == "-"
	}
	return false
}

func curlToStdout(args []string) bool {
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			break
		}
		if arg == "" || arg == "--remote-name" || arg == "--remote-name-all" || arg == "--head" {
			return false
		}
		if value, ok := strings.CutPrefix(arg, "--output="); ok {
			if value != "-" {
				return false
			}
			continue
		}
		if arg == "--output" {
			index++
			if index == len(args) || args[index] != "-" {
				return false
			}
		} else if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") {
			flags, value, output := strings.Cut(arg, "o")
			if strings.ContainsAny(flags, "OI") {
				return false
			}
			if output {
				if value == "" {
					index++
					if index == len(args) {
						return false
					}
					value = args[index]
				}
				if value != "-" {
					return false
				}
			}
		}
	}
	return true
}

func wgetDestination(args []string) string {
	var destination string
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			break
		}
		if value, ok := strings.CutPrefix(arg, "--output-document="); ok {
			destination = value
			continue
		}
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") {
			if _, value, ok := strings.Cut(arg, "O"); ok && value != "" {
				destination = value
				continue
			}
		}
		if arg == "--output-document" ||
			strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.HasSuffix(arg, "O") {
			destination = ""
			if index+1 < len(args) {
				index++
				destination = args[index]
			}
		}
	}
	return destination
}

func shellFromStdin(stmt *syntax.Stmt) bool {
	args := commandArgs(stmt, "0")
	if len(args) == 0 || !isShell(path.Base(args[0])) {
		return false
	}
	explicitStdin := false
	for index, arg := range args[1:] {
		if arg == "-" || arg == "--" {
			return explicitStdin || index == len(args)-2
		}
		if !strings.HasPrefix(arg, "-") {
			return explicitStdin
		}
		if strings.HasPrefix(arg, "--") || strings.ContainsAny(arg, "cOo") {
			return false
		}
		explicitStdin = explicitStdin || strings.Contains(arg, "s")
	}
	return true
}

func isShell(name string) bool {
	return name == "bash" || name == "sh" || name == "dash"
}
