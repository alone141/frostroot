package cli

import (
	"slices"
	"testing"

	"frostroot/internal/form"
)

// TestWindowsTimezoneNameReadsTheRegistry is the one test that reads this
// machine's real timezone: the registry read itself, which every other
// test fakes. It only checks that the read works and names a zone CLDR's
// table knows; which zone that is depends on the machine.
func TestWindowsTimezoneNameReadsTheRegistry(t *testing.T) {
	name, err := windowsTimezoneName()
	if err != nil {
		t.Fatalf("windowsTimezoneName: %v", err)
	}
	if name == "" {
		t.Fatal("windowsTimezoneName named no zone")
	}
	zone := form.HostTimezone(form.Host{WindowsTimezone: windowsTimezoneName})
	t.Logf("this Windows's timezone is %q, which the form gives as %q", name, zone)
	// The Windows zones CLDR knows whose zone the form does not offer, and
	// so answer UTC; form's TestEveryWindowsZoneIsOneTheFormOffers holds
	// the same list.
	knownAsUTC := []string{
		"UTC", "Dateline Standard Time", "Greenwich Standard Time",
		"UTC+12", "UTC+13", "UTC-02", "UTC-08", "UTC-09", "UTC-11",
	}
	if zone == "UTC" && !slices.Contains(knownAsUTC, name) {
		t.Errorf("CLDR's table does not know this Windows's timezone %q", name)
	}
}
