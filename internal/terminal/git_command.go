package terminal

import (
	"regexp"
	"strings"
)

// Match only flat PowerShell commands with literal arguments. Quotes may
// contain spaces and separators. Subexpressions, redirections, backticks,
// comments and control flow are deliberately outside this grammar.
const (
	psArg    = `(?:[\pL\pN_.:/\\*?=%+!~-]+|'(?:[^'\r\n]|'')*'|"(?:[^"$` + "`" + `\r\n]|"")*")`
	psArgs   = `(?:[ \t]+` + psArg + `)*`
	psRead   = `(?:git(?:\.exe)?|Get-Content|Write-Output|echo|Get-ChildItem|Get-Location|Set-Location|cd|Start-Sleep|Select-Object|select|Sort-Object|sort)` + psArgs
	psBefore = `(?:` + psRead + `(?:[ \t]*\|[ \t]*` + psRead + `)*[ \t\r]*[;\n][; \t\r\n]*)*`
	gitPath  = `(?:[ \t]+(?-i:--no-pager|-C[ \t]+` + psArg + `))*`
)

// Groups are the final pipeline, executable, Git subcommand, arguments and
// optional Select-Object command. Match boundaries preserve the original text.
var gitPipeline = regexp.MustCompile(`(?i)^[; \t\r\n]*` + psBefore + `((git(?:\.exe)?)` + gitPath +
	`[ \t]+((?-i:grep|tag))(` + psArgs + `)(?:[ \t]*\|[ \t]*(Select-Object|select)[ \t]+-First[ \t]+[1-9][0-9]*)?)[; \t\r\n]*$`)

var gitArgument = regexp.MustCompile(psArg)

func gitShellCommand(source string) string {
	// PowerShell also recognizes typographic quotation marks and a stop-parsing token.
	if len(source) > 24<<10 || !strings.Contains(strings.ToLower(source), "git") ||
		strings.Contains(source, "--%") || strings.ContainsAny(source, "‘’‚‛“”„‟") {
		return source
	}
	m := gitPipeline.FindStringSubmatchIndex(source)
	if m == nil {
		return source
	}
	pipeline, name := source[m[2]:m[3]], source[m[4]:m[5]]
	args := gitArgument.FindAllString(source[m[8]:m[9]], -1)
	var lookup, check, run string
	if source[m[6]:m[7]] == "grep" {
		if m[10] >= 0 || !gitSearch(args) {
			return source
		}
		// Windows PowerShell normally collapses all native errors to 1.
		// Clear a previous program's code so a failure to start Git cannot
		// look like an empty search. Keep stdout and stderr intact.
		run = "$LASTEXITCODE=$null; " + pipeline + `
if ($?) { exit 0 }
if ($LASTEXITCODE -eq 1) { 'No matches (git grep exit 1).'; exit 0 }
if ($null -ne $LASTEXITCODE) { exit $LASTEXITCODE }
exit 1`
	} else {
		if m[10] < 0 || !gitTagListing(args) {
			return source
		}
		selectName := source[m[10]:m[11]]
		lookup = "$dfxSelector=$ExecutionContext.InvokeCommand.GetCommand('" + selectName + "','All'); " +
			"if ($dfxSelector -is [System.Management.Automation.AliasInfo]) { $dfxSelector=$dfxSelector.ResolvedCommand }; "
		check = " -and $dfxSelector.ImplementingType.FullName -eq 'Microsoft.PowerShell.Commands.SelectObjectCommand'"
		run = pipeline + " -Wait"
	}
	// A user-defined git function or Select-Object must receive the exact
	// original command. Both branches are literal and only one ever runs.
	script := source[:m[2]] + "$dfxGit=$ExecutionContext.InvokeCommand.GetCommand('" + name + "','All'); " + lookup +
		"if ($dfxGit -is [System.Management.Automation.ApplicationInfo] -and $dfxGit.Name -ieq 'git.exe'" + check + ") {\n" +
		run + "\n} else {\n" + pipeline + "\n}"
	// Leave room for powershell.exe's arguments and Windows quote escaping.
	if len(script)*2+512 >= 32767 {
		return source
	}
	return script
}

func gitSearch(args []string) bool {
	if len(args) == 0 {
		return false
	}
	for _, arg := range args {
		arg = strings.Trim(arg, "'\"")
		if arg == "--" {
			break
		}
		if (arg == "-h" && len(args) == 1) || arg == "--help" ||
			(strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg, "O")) ||
			strings.HasPrefix(arg, "--open") {
			return false
		}
	}
	return true
}

func gitTagListing(args []string) bool {
	list := false
	for _, arg := range args {
		arg = strings.Trim(arg, "'\"")
		switch {
		case arg == "-l" || arg == "--list":
			list = true
		case strings.HasPrefix(arg, "--sort="), strings.HasPrefix(arg, "--format="), arg == "--ignore-case", arg == "-i":
		case !strings.HasPrefix(arg, "-") && list:
		default:
			return false
		}
	}
	return true
}
