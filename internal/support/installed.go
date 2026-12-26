package support

import "errors"

// Installed reports whether support access is on this PC, whole or in part, set up by any earlier run. Her window asks
// it, without an administrator: what she chose in this run says nothing about what an earlier one left.
//
// The answer is the gate's folder. The setup makes it as its first step, before it changes anything else, and the removal
// deletes it as its last, only when every other part is gone; a setup that was refused never makes it. Its content is for
// administrators, that it is there is not. Where even that does not answer, because another person of this PC set it up,
// the gate's service does. The account jules-support says nothing: the setup refuses a PC that has one of its own.
func Installed() (bool, error) { return isInstalled(gateDirThere, serviceThere) }

// EntryThere reports whether her Start-menu entry «Jules Fernwartung» is there. Everybody may look into that folder. The
// setup makes the entry late and the removal takes it early, so support access that is there in part may have none.
func EntryThere() (bool, error) { return entryThere() }

func isInstalled(folder, service func() (bool, error)) (bool, error) {
	there, ferr := folder()
	if ferr == nil {
		return there, nil
	}
	there, serr := service()
	if serr == nil {
		return there, nil
	}
	return false, errors.Join(ferr, serr)
}
