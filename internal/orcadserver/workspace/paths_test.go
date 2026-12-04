package workspace

import "testing"

func TestWorktreeIDsAndWindowsPathEquivalence(t *testing.T) {
	// Git forward-slash vs Windows backslash + drive case must compare equal while keeping verbatim IDs.
	gitID := `repo-123::C:/Users/DACSANG/Projects/Dự-Án-Unicode`
	winID := `repo-123::c:\Users\dacsang\projects\dự-án-unicode\`
	if !WorktreeIDsEqual(gitID, winID) {
		t.Fatalf("expected Windows git and folder worktree IDs to match: %q vs %q", gitID, winID)
	}

	// Distinct folder workspace suffix must NOT collide with main folder row.
	instA := `repo-123::C:\Users\DACSANG\Folder::workspace:11111111-1111-4111-8111-111111111111`
	instB := `repo-123::C:/Users/DACSANG/Folder::workspace:22222222-2222-4222-8222-222222222222`
	mainFolder := `repo-123::C:\Users\DACSANG\Folder`
	if WorktreeIDsEqual(instA, instB) || WorktreeIDsEqual(instA, mainFolder) {
		t.Fatal("distinct folder workspace instances collided")
	}
	if !WorktreeIDsEqual(instA, `repo-123::c:/users/dacsang/folder::workspace:11111111-1111-4111-8111-111111111111`) {
		t.Fatal("same folder workspace instance with normalized slashes should match")
	}

	// WSL UNC paths must fold host+distro case while preserving Linux case-sensitive tail!
	wslUpper := `\\wsl.localhost\Ubuntu-24.04\home\dev\MyRepo`
	wslDollar := `//wsl$/ubuntu-24.04/home/dev/MyRepo/`
	wslDiffCaseTail := `//wsl.localhost/ubuntu-24.04/home/dev/myrepo`
	if NormalizePathForComparison(wslUpper) != NormalizePathForComparison(wslDollar) {
		t.Fatalf("expected wsl.localhost and wsl$ same tail to match: %q vs %q",
			NormalizePathForComparison(wslUpper), NormalizePathForComparison(wslDollar))
	}
	if NormalizePathForComparison(wslUpper) == NormalizePathForComparison(wslDiffCaseTail) {
		t.Fatal("WSL Linux path tail case difference was wrongly folded")
	}

	// Standard SMB UNC path folds case on Windows UNC shares.
	uncA := `\\FileServer\TeamShare\Workspace\Alpha`
	uncB := `//fileserver/teamshare/workspace/alpha/`
	if NormalizePathForComparison(uncA) != NormalizePathForComparison(uncB) {
		t.Fatalf("expected SMB UNC paths to normalize identically: %q vs %q",
			NormalizePathForComparison(uncA), NormalizePathForComparison(uncB))
	}

	// macOS NFD vs NFC Unicode paths must compare equal!
	nfc := "/Users/evan1/Projects/caf\u00e9"
	nfd := "/Users/evan1/Projects/cafe\u0301"
	if NormalizePathForComparison(nfc) != NormalizePathForComparison(nfd) {
		t.Fatalf("expected NFC and NFD paths to normalize identically: %q vs %q",
			NormalizePathForComparison(nfc), NormalizePathForComparison(nfd))
	}

	// WorktreeIdentityKey must percent-encode ':' inside hostId and instanceId so delimiters never collide.
	keyA := WorktreeIdentityKey("host:one", "inst")
	keyB := WorktreeIdentityKey("host", "one:inst")
	if keyA == keyB {
		t.Fatalf("WorktreeIdentityKey delimiter collision: %q == %q", keyA, keyB)
	}
}
