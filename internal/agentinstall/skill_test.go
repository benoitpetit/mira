package agentinstall

import (
	"strings"
	"testing"
)

func TestNativeSkillListsOnlyMCPTools(t *testing.T) {
	skill := NativeSkill("api")
	for _, tool := range []string{"mira_recall", "mira_store", "mira_load", "mira_consolidate"} {
		if !strings.Contains(skill, tool) {
			t.Errorf("skill missing %s", tool)
		}
	}
	for _, unavailable := range []string{"soul_capture", "soul_recall"} {
		if strings.Contains(skill, unavailable) {
			t.Errorf("skill advertises unavailable tool %s", unavailable)
		}
	}
}

func TestMergeManagedSkillKeepsFrontMatterAndUserContent(t *testing.T) {
	merged, err := MergeManagedSkill("---\nname: mira\n---\nUser note.\n", NativeSkill("api"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(merged, "---\nname: mira\n") || !strings.Contains(merged, "User note.") || !strings.Contains(merged, "MIRA:BEGIN") {
		t.Fatalf("unexpected skill content: %q", merged)
	}
}

func TestNativeSkillWithoutWing(t *testing.T) {
	generic := NativeSkill("")
	if strings.Contains(generic, `wing ""`) {
		t.Fatalf("generic skill still names an empty wing:\n%s", generic)
	}
	if !strings.Contains(generic, "current project") {
		t.Fatalf("generic skill does not explain wing resolution:\n%s", generic)
	}
	if project := NativeSkill("api"); !strings.Contains(project, `"api"`) {
		t.Fatalf("project skill lost its wing:\n%s", project)
	}
}

func TestNativeSkillDefaultsAgentSavedMemoryToEnglish(t *testing.T) {
	skill := NativeSkill("api")
	for _, want := range []string{
		"write the memory content in English by default",
		"soul/identity entry yourself",
		"explicitly asks to save a memory or soul entry in another language",
		"content captured automatically by MIRA keeps its original language",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("skill missing %q", want)
		}
	}
}
