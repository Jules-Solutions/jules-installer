// Package winclip empties her clipboard without putting anything on it.
//
// The window's runtime clears the clipboard by writing an empty text, which
// Windows may keep as one more entry of its clipboard history (Win+V).
// Empty places no data at all, so the program adds nothing to the history or
// the cloud clipboard. (The documented exclusion formats, such as
// CanIncludeInClipboardHistory, mark data an application places; there is
// none here. They cannot reach back to an entry another program made, such
// as the key she copied in her browser.)
package winclip

import "errors"

// ErrUnsupported: this system has no Windows clipboard.
var ErrUnsupported = errors.ErrUnsupported
