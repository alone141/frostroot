package cli

import (
	"context"
	"path/filepath"

	"frostroot/internal/form"
)

const editUsageText = `usage: frostroot edit [--plain] [--mirror URL] [--python-index URL] [--ca-bundle FILE] [--insecure] [--refresh-index]

Open frostroot.toml in the form with its current values and write it back.
The file is regenerated from frostroot's template, so its explanatory
comments come back and any comments you added do not. The full-screen form
can move the recipe to the other distribution, or to the other target, a
WSL tarball or a disk image; --plain keeps its own. Without --mirror, the
form's index comes from the mirror the recipe's [archive] names, if any.

` + mirrorUsageText + indexUsageText

func (a *App) runEdit(args []string) int {
	flags := a.newFlagSet("edit", editUsageText)
	plain := flags.Bool("plain", false, "ask line by line instead of showing the full-screen form")
	indexOptions := addIndexFlags(flags, recipeMirrorUsage)
	if exitCode, stop := a.parseFlags(flags, args); stop {
		return exitCode
	}
	if !a.checkIndexFlags("edit", indexOptions) {
		return exitUserError
	}
	imageRecipe, ok := a.loadValidatedRecipe()
	if !ok {
		return exitUserError
	}
	initial := form.FromRecipe(imageRecipe)
	// --mirror names the mirror once, in the recipe; without it, the form's
	// index comes from the mirror the recipe already names.
	if indexOptions.mirror != "" {
		initial[form.KeyArchiveURL] = indexOptions.mirror
	} else {
		indexOptions.mirror = imageRecipe.ArchiveURL()
	}
	indexOptions.pythonIndex = pythonIndexFor(indexOptions.pythonIndex, imageRecipe)
	indexOptions.certificates = imageRecipe.CertificatePaths()
	indexes, ok := a.packageIndexes(indexOptions)
	if !ok {
		return exitUserError
	}
	exitCode, _ := a.runRecipeForm(context.Background(), "edit", initial, filepath.Join(a.RecipeDir, recipeFileName), true, *plain, form.Fixed{}, nil, nil, indexes)
	return exitCode
}
