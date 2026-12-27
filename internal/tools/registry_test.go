package tools

import "testing"

func TestRegistryReadOnlyKeepsReadToolsAndRemembersTheRest(t *testing.T) {
	full := DefaultRegistry(&Workspace{Root: t.TempDir()}, nil)
	ro := full.ReadOnly()
	for _, tool := range ro.List() {
		if tool.Risk() != RiskRead {
			t.Errorf("%s has risk %d in a read-only registry", tool.Name(), tool.Risk())
		}
	}
	if _, ok := ro.Get("read_file"); !ok {
		t.Error("read_file is missing")
	}
	for _, name := range []string{"write_file", "edit_file", "run_command"} {
		if _, ok := ro.Get(name); ok || !ro.Hidden(name) || !ro.Without("grep").Hidden(name) || full.Hidden(name) {
			t.Errorf("%s: want absent and hidden in the read-only copies, not hidden in the original", name)
		}
	}
	if ro.Hidden("made_up") {
		t.Error("a made-up tool must not count as hidden")
	}
	if _, ok := full.Without("grep").Get("grep"); ok {
		t.Error("Without kept grep")
	}
}
