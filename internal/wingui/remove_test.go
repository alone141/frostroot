package wingui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"frostroot/internal/gui"
)

// pageWords returns what the blocks of a page say, labels and text.
func pageWords(page Page) string {
	var words strings.Builder
	for _, block := range page.Blocks {
		words.WriteString(block.Label + "\n" + block.Text + "\n")
	}
	return words.String()
}

// actionLabeled returns the button of the page with label, if there is one.
func actionLabeled(page Page, label string) (Action, bool) {
	for _, action := range page.AllActions() {
		if action.Label == label {
			return action, true
		}
	}
	return Action{}, false
}

// listed returns the folders of the images the side list shows.
func listed(page Page) []string {
	var dirs []string
	if page.Side != nil {
		for _, row := range page.Side.Rows {
			dirs = append(dirs, row.Value)
		}
	}
	return dirs
}

// press presses the button with label, failing the test without one.
func press(t *testing.T, c *Controller, host *fakeHost, label string) {
	t.Helper()
	action, ok := actionLabeled(host.page, label)
	if !ok {
		t.Fatalf("no %q button on the page:\n%s", label, pageWords(host.page))
	}
	if action.Disabled {
		t.Fatalf("the %q button is grayed out", label)
	}
	c.Act(action.ID)
}

// TestDeleteAsksThenSendsTheImageToTheRecycleBin: Delete asks on the page
// first; the answer Delete takes the image off the list, says where it
// went and shows the next image.
func TestDeleteAsksThenSendsTheImageToTheRecycleBin(t *testing.T) {
	c, host, _ := newWindow(t)
	if c.selected != demoLab {
		t.Fatalf("home shows %s, want lab", c.selected)
	}
	press(t, c, host, "&Delete…")
	if words := pageWords(host.page); !strings.Contains(words, "Delete lab?") || !strings.Contains(words, "Recycle Bin") {
		t.Fatalf("the page does not ask:\n%s", words)
	}
	press(t, c, host, "&Delete")
	if slices.Contains(listed(host.page), demoLab) {
		t.Errorf("lab is still listed: %q", listed(host.page))
	}
	if words := pageWords(host.page); !strings.Contains(words, "lab is in the Recycle Bin.") {
		t.Errorf("the page does not say where lab went:\n%s", words)
	}
	if c.selected != demoCourse {
		t.Errorf("home shows %s, want the next image", c.selected)
	}
}

// TestKeepItLeavesTheImage: the other answer changes nothing.
func TestKeepItLeavesTheImage(t *testing.T) {
	c, host, _ := newWindow(t)
	press(t, c, host, "&Delete…")
	press(t, c, host, "&Keep it")
	if !slices.Contains(listed(host.page), demoLab) {
		t.Errorf("lab left the list: %q", listed(host.page))
	}
	if strings.Contains(pageWords(host.page), "Delete lab?") {
		t.Errorf("the question is still asked:\n%s", pageWords(host.page))
	}
}

// TestAnOpenedFolderIsOnlyRemovedFromTheList: a folder the person opened
// is offered as "Remove from list", which says its files stay, and the
// list forgets it.
func TestAnOpenedFolderIsOnlyRemovedFromTheList(t *testing.T) {
	c, host, _ := newWindow(t)
	c.Chose("images", demoRouter)
	if _, ok := actionLabeled(host.page, "&Delete…"); ok {
		t.Error("an opened folder is offered Delete")
	}
	press(t, c, host, "Remove from &list…")
	if words := pageWords(host.page); !strings.Contains(words, "Remove router from the list?") || !strings.Contains(words, "Its folder stays where it is") {
		t.Fatalf("the page does not ask:\n%s", words)
	}
	press(t, c, host, "&Remove")
	if slices.Contains(listed(host.page), demoRouter) {
		t.Errorf("router is still listed: %q", listed(host.page))
	}
	if words := pageWords(host.page); !strings.Contains(words, "router is off the list.") || !strings.Contains(words, demoRouter) {
		t.Errorf("the page does not say the folder stays:\n%s", words)
	}
}

// TestAnImageThatDoesNotReadCanBeRemoved: a folder whose recipe does not
// read is offered the same button.
func TestAnImageThatDoesNotReadCanBeRemoved(t *testing.T) {
	c, host, _ := newWindow(t)
	c.Chose("images", demoBroken)
	press(t, c, host, "Remove from &list…")
	press(t, c, host, "&Remove")
	if slices.Contains(listed(host.page), demoBroken) {
		t.Errorf("the folder is still listed: %q", listed(host.page))
	}
}

// TestDeleteWaitsForAJob: while a job runs, the button is grayed out.
func TestDeleteWaitsForAJob(t *testing.T) {
	c, host, commands := newWindow(t)
	looked := false
	commands.build = func(context.Context, gui.BuildRequest, func(gui.Event)) gui.Outcome {
		c.navigate(route{name: routeHome})
		action, ok := actionLabeled(host.page, "&Delete…")
		if !ok || !action.Disabled {
			t.Errorf("Delete while a build runs = %+v, %v; want it grayed out", action, ok)
		}
		looked = true
		return gui.Outcome{}
	}
	c.startBuild(demoCourse, false)
	if !looked {
		t.Fatal("the build never ran")
	}
}

// TestDeleteSaysWhyItCouldNot: a failure is said, and the image stays.
func TestDeleteSaysWhyItCouldNot(t *testing.T) {
	c, host, commands := newWindow(t)
	commands.removeErr = errors.New("moving it to the Recycle Bin: access denied")
	press(t, c, host, "&Delete…")
	press(t, c, host, "&Delete")
	if words := pageWords(host.page); !strings.Contains(words, "frostroot could not delete lab.") || !strings.Contains(words, "access denied") {
		t.Errorf("the page does not say why:\n%s", words)
	}
	if !slices.Contains(listed(host.page), demoLab) {
		t.Errorf("lab left the list: %q", listed(host.page))
	}
}
