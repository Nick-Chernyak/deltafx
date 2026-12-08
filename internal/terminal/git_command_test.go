package terminal

import (
	"strings"
	"testing"
)

func TestGitShellCommandRecognizesLiteralFinalPipeline(t *testing.T) {
	tests := []struct{ command, marker string }{
		{"git grep -F 'name: package' -- 'dir/*lock*'", "No matches"},
		{"git grep -h --regexp=FOO", "No matches"},
		{"git.exe --no-pager -C 'a;b' grep -e 'it''s; literal | text'", "No matches"},
		{"git grep found -- package.json; git grep missing -- '*lock*'", "No matches"},
		{"Start-Sleep -Milliseconds 250; set-location 'a b'; git grep missing", "No matches"},
		{"git tag | Select-Object -First 25", " -Wait"},
		{"git grep missing | select -First 1;\r\ngit -C . tag --list 'v*' --sort=-v:refname | select -First 5;", " -Wait"},
	}
	for _, tt := range tests {
		got := gitShellCommand(tt.command)
		if got == tt.command || !strings.Contains(got, tt.marker) {
			t.Errorf("did not recognize %q", tt.command)
		}
	}
}

func TestGitShellCommandLeavesOtherScriptsAlone(t *testing.T) {
	for _, cmd := range []string{
		"git grep missing; git tag", "git grep x | Write-Output", "git GREP bad",
		"git -c color.ui=never grep x", "git grep missing; exit 1",
		"git grep -Oless pattern", "git grep -inO pattern", "git grep --open-files-in-pager=less x",
		"git tag new-tag | Select-Object -First 1", "git tag --list -d v1 | select -First 1",
		"Get-Process | Select-Object -First 25", "git tag | Select-Object -First 25 -Wait",
		"git tag | select -First $count", "Write-Output 'git tag | select -First 25'",
		"git tag | Where-Object { $_ -like 'v*' } | select -First 1",
		"git tag | Select-Object -First 2 > output", "git grep 'x' # git tag | select -First 1",
		"git grep --% --x | select -First 2", "git grep x; if ($?) { git grep y }",
		"git grep 'unterminated; git grep x", "git grep $pattern", "git grep $(Get-Content foo)",
		"git grep @args", "git grep 'x’ ; git grep y #'", "git grep \"x” ; git grep y #\"",
		"git grep " + strings.Repeat("x", 25<<10), "git grep " + strings.Repeat("x", 10<<10),
	} {
		if got := gitShellCommand(cmd); got != cmd {
			t.Errorf("rewrote %q", cmd[:min(len(cmd), 100)])
		}
	}
}
