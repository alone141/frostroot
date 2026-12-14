package wingui

import "frostroot/internal/gui"

// removeAction is the button that takes the image in dir off the list:
// "Delete" for a folder the window made, which goes to the Recycle Bin,
// and "Remove from list" for one it was asked to open, whose files stay.
// It asks first, on the page, and is grayed out while a job runs, since
// the job may be of this image.
func (c *Controller) removeAction(image gui.Image, busy bool) Action {
	label := "&Delete…"
	if image.Opened {
		label = "Remove from &list…"
	}
	return disabledIf(busy, c.action(label, func() {
		c.removing = image.Dir
		c.render()
	}))
}

// removeBlocks ask whether to take the image off the list, when its
// button was pressed: what happens to its files, and the two answers.
func (c *Controller) removeBlocks(image gui.Image) []Block {
	if c.removing != image.Dir {
		return nil
	}
	name := c.imageName(image.Dir)
	keep := escape(c.action("&Keep it", func() {
		c.removing = ""
		c.render()
	}))
	if image.Opened {
		return []Block{banner(ToneWarn, "Remove "+name+" from the list?",
			"Its folder stays where it is, with every file in it; \"Open an image folder\" brings it back.",
			c.action("&Remove", func() { c.removeImage(image.Dir) }), keep)}
	}
	return []Block{banner(ToneWarn, "Delete "+name+"?",
		"Its folder goes to the Recycle Bin: the description, the built file and the offline copy, if it has them. You can restore it from there. A distribution already imported into WSL from it stays in WSL.",
		c.action("&Delete", func() { c.removeImage(image.Dir) }), keep)}
}

// removeImage takes the image in dir off the list, and shows home with
// the next image, or says why it could not.
func (c *Controller) removeImage(dir string) {
	c.removing = ""
	if c.jobRunning() {
		c.setNotice(ToneWarn, "One thing at a time.", jobSentence(c.job.job, c.imageName(c.job.job.Dir))+" is running. Delete the image when it is done.")
		c.render()
		return
	}
	name := c.imageName(dir)
	c.beginPage()
	c.async(func() func() {
		removed, err := c.commands.RemoveImage(dir)
		return func() {
			switch {
			case err != nil:
				c.setNotice(ToneBad, "frostroot could not delete "+name+".", err.Error())
			case removed.Recycled:
				c.setNotice(ToneInfo, name+" is in the Recycle Bin.", "Restore its folder from there to have it back.")
				c.selected = ""
			default:
				c.setNotice(ToneInfo, name+" is off the list.", "Its folder is where it was: "+dir)
				c.selected = ""
			}
			// Home again, with the image list read anew and the first image
			// chosen; this PC needs no second look for that.
			c.generation++
			c.renderHome(false)
		}
	})
}
