package builder

import (
	"testing"

	"frostroot/internal/distro"
	"frostroot/internal/recipe"
)

// guestRecipeDir is the guest the Windows build boots: its recipe and the
// lock committed beside it.
const guestRecipeDir = "../../guest"

// TestGuestLockDescribesGuestRecipe holds the committed guest lock to the
// recipe beside it, as an offline build checks them before it starts: a
// recipe edited without building and committing a new lock fails here, not
// in the release, which rebuilds the guest from the lock.
func TestGuestLockDescribesGuestRecipe(t *testing.T) {
	guestRecipe, err := recipe.Load(guestRecipeDir + "/frostroot.toml")
	if err != nil {
		t.Fatal(err)
	}
	if problems := recipe.Validate(guestRecipe); len(problems) != 0 {
		t.Fatalf("the guest recipe does not validate: %q", problems)
	}
	if target := guestRecipe.Target(); target != recipe.TargetDisk {
		t.Errorf("the guest recipe's target is %q, want %q: the guest is a disk image QEMU boots", target, recipe.TargetDisk)
	}
	release, err := distro.Lookup(guestRecipe.Image.Release, guestRecipe.Image.Arch)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planOffline(guestRecipeDir, guestRecipe, release)
	if err != nil {
		t.Fatalf("the guest lock does not describe the guest recipe: %v; build guest/ online, commit the new lock and update internal/remote/guestpin.go with what scripts/guest-image.sh prints", err)
	}
	if plan.lock.Disk == nil {
		t.Error("the guest lock records no [disk] layout, which an offline disk build makes the image from")
	}
}
