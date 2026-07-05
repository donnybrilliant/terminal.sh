package cmd_test

// Reproducer for Issue #7:
//   `get <tool>` in a server session silently fails with "server not found: record not found"
//   because the server IP is extracted by splitting currentServerPath on "." and taking the
//   last segment — which breaks dotted hostnames like "home.pc" (yields "pc") and dotted
//   numeric IPs like "192.168.1.1" (yields "1").
//
//   Additionally, the progress bar was rendered before the async operation ran, so even a
//   guaranteed-to-fail invocation showed a completed download bar.

import (
	"path/filepath"
	"strings"
	"testing"

	"terminal-sh/cmd"
	"terminal-sh/database"
	"terminal-sh/filesystem"
	"terminal-sh/models"
	"terminal-sh/services"

	"github.com/google/uuid"
)

// newCmdTestDB opens a fresh in-memory SQLite database for a test.
func newCmdTestDB(t *testing.T) *database.Database {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "cmd-test.db")
	db, err := database.NewDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to open test database: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Fatalf("failed to close test database: %v", err)
		}
	})
	return db
}

// setupHandlerWithServer creates a CommandHandler whose currentServerPath is serverIP
// and seeds the database with a Server record for that IP.
func setupHandlerWithServer(t *testing.T, db *database.Database, serverIP string, serverTools []string) *cmd.CommandHandler {
	t.Helper()

	// Seed a server with the given identifier and tool list.
	server := models.Server{
		IP:    serverIP,
		Tools: serverTools,
	}
	if err := db.Create(&server).Error; err != nil {
		t.Fatalf("seed server %q: %v", serverIP, err)
	}

	// Minimal user (no DB record needed for the path-extraction tests).
	user := &models.User{
		ID:       uuid.New(),
		Username: "tester",
	}

	vfs := filesystem.NewVFS("tester")
	userService := services.NewUserService(db, "test-jwt-secret")
	h := cmd.NewCommandHandler(db, vfs, user, userService, nil)
	h.SetCurrentServerPath(serverIP)
	return h
}

// TestGetSingleArgDottedHostnameNoServerNotFound verifies that
// `get <tool>` when connected to a server whose hostname contains a dot
// (e.g. "home.pc") does NOT produce "server not found: ..." — the root cause
// of the Issue #7 reproducer.
func TestGetSingleArgDottedHostnameNoServerNotFound(t *testing.T) {
	db := newCmdTestDB(t)
	h := setupHandlerWithServer(t, db, "home.pc", []string{"password_cracker"})

	result := h.Execute("get password_cracker")

	// The bug produced "server not found: record not found" because the path
	// extraction code split "home.pc" on "." and used only "pc" as the target IP.
	if result.Error != nil && strings.Contains(result.Error.Error(), "server not found") {
		t.Fatalf("got 'server not found' for dotted hostname 'home.pc': %v\n"+
			"(was 'pc' used as the server identifier instead of 'home.pc'?)", result.Error)
	}
}

// TestGetSingleArgNestedDottedHostname verifies extraction when the server path
// contains a ".localNetwork." segment (nested connection) and the leaf server
// has a dotted hostname.
func TestGetSingleArgNestedDottedHostname(t *testing.T) {
	db := newCmdTestDB(t)
	// We're connected through parent.box → localNetwork → child.node
	h := setupHandlerWithServer(t, db, "child.node", []string{"password_cracker"})
	// Simulate a nested path as stored by the SSH connect flow.
	h.SetCurrentServerPath("parent.box.localNetwork.child.node")

	result := h.Execute("get password_cracker")

	if result.Error != nil && strings.Contains(result.Error.Error(), "server not found") {
		t.Fatalf("got 'server not found' for nested dotted hostname: %v\n"+
			"(currentServerPath=%q)", result.Error, "parent.box.localNetwork.child.node")
	}
}

// TestGetNoProgressBarOnValidationFailure verifies that when `get <tool>` fails
// the pre-flight server/tool validation, the returned CommandResult does NOT
// carry a StartProgress (i.e. no fake download bar is shown).
func TestGetNoProgressBarOnValidationFailure(t *testing.T) {
	db := newCmdTestDB(t)
	// Server exists but does NOT have the requested tool.
	h := setupHandlerWithServer(t, db, "home.pc", []string{"other_tool"})

	result := h.Execute("get password_cracker")

	if result.StartProgress != nil {
		t.Fatal("CommandResult has a StartProgress even though pre-flight validation should have failed: " +
			"the progress bar must not render when the command is already known to fail")
	}
	if result.Error == nil {
		t.Fatal("expected an error when requesting a tool not present on the server")
	}
}
