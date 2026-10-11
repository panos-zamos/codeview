// Package install holds the systemd user unit that starts codeview at login
// and starts it again after a crash (D009).
//
// The owner copies codeview.service from this directory to
// ~/.config/systemd/user/. The README gives the steps.
package install

import _ "embed"

// UnitName is the file name of the unit below ~/.config/systemd/user/.
const UnitName = "codeview.service"

// Unit is the text of codeview.service in this directory.
//
//go:embed codeview.service
var Unit string
