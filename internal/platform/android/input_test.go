package android

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/testhost"
)

// TestInputFieldCompositionEndsBeforeBlur compiles and runs the real Android
// InputField.java on the host JVM to verify composition teardown on blur,
// disable or read-only (#1563), in-place focused setValue, and native
// Editable.replace selection replacement (InputField.insertText, #4599).
func TestInputFieldCompositionEndsBeforeBlur(t *testing.T) {
	runJavaAlgorithm(t, "inputfield", "InputFieldCheck", nil, "Protocol", "InputField", "SelectionColors")
}

// TestInsertTextProtocolMatchesDriver verifies that Protocol.java's
// ITEM_INSERT_TEXT constant matches driver.ItemInsertText and that
// NsgoView.java dispatches it to InputField.insertText.
func TestInsertTextProtocolMatchesDriver(t *testing.T) {
	testhost.RequireSource(t)

	protoBytes, err := os.ReadFile(filepath.Join("java", "dev", "oneo", "nsgo", "Protocol.java"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`static final int ITEM_INSERT_TEXT = (\d+);`)
	m := re.FindSubmatch(protoBytes)
	if m == nil {
		t.Fatal("Protocol.java missing ITEM_INSERT_TEXT")
	}
	got, err := strconv.Atoi(string(m[1]))
	if err != nil || got != int(driver.ItemInsertText) {
		t.Fatalf("Protocol.java ITEM_INSERT_TEXT = %q, want %d", string(m[1]), int(driver.ItemInsertText))
	}

	viewBytes, err := os.ReadFile(filepath.Join("java", "dev", "oneo", "nsgo", "NsgoView.java"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(viewBytes), "case Protocol.ITEM_INSERT_TEXT:") {
		t.Fatal("NsgoView.java does not handle Protocol.ITEM_INSERT_TEXT")
	}
}

// TestEditCommandProtocolMatchesDriver verifies that Protocol.java's
// ITEM_EDIT_COMMAND and EDIT_* constants match the driver's and that
// NsgoView.java dispatches it to InputField.editCommand.
func TestEditCommandProtocolMatchesDriver(t *testing.T) {
	testhost.RequireSource(t)
	protoBytes, err := os.ReadFile(filepath.Join("java", "dev", "oneo", "nsgo", "Protocol.java"))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{
		"ITEM_CLEAR_TEXT_SELECTION": int(driver.ItemClearTextSelection),
		"ITEM_EDIT_COMMAND":         int(driver.ItemEditCommand), "ITEM_COMMIT_COMPOSITION": int(driver.ItemCommitComposition),
		"EDIT_CUT": int(driver.EditCut), "EDIT_COPY": int(driver.EditCopy), "EDIT_PASTE": int(driver.EditPaste),
		"EDIT_SELECT_ALL": int(driver.EditSelectAll), "EDIT_UNDO": int(driver.EditUndo), "EDIT_REDO": int(driver.EditRedo),
	} {
		m := regexp.MustCompile(`static final int ` + name + ` = (\d+);`).FindSubmatch(protoBytes)
		if m == nil {
			t.Errorf("Protocol.java missing %s", name)
			continue
		}
		if got, _ := strconv.Atoi(string(m[1])); got != want {
			t.Errorf("Protocol.java %s = %d, want %d", name, got, want)
		}
	}
	viewBytes, err := os.ReadFile(filepath.Join("java", "dev", "oneo", "nsgo", "NsgoView.java"))
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []string{"ITEM_CLEAR_TEXT_SELECTION", "ITEM_EDIT_COMMAND", "ITEM_COMMIT_COMPOSITION"} {
		if !strings.Contains(string(viewBytes), "case Protocol."+item+":") {
			t.Fatalf("NsgoView.java does not handle Protocol.%s", item)
		}
	}
}
