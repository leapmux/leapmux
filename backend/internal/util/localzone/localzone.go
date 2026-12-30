// Package localzone finds the IANA name of the time zone of this machine, such as "Asia/Seoul". time.Local has the rules of
// this zone, but it knows no name for them.
package localzone

import "errors"

// errUnknown says that the machine has a time zone without a name that LeapMux can find.
var errUnknown = errors.New("LeapMux cannot find the name of the time zone of this machine")

// Name returns the name of the time zone of this machine. It asks the system each time, because the user can change the zone.
func Name() (string, error) { return name() }
