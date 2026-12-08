package form

import (
	"errors"
	"maps"
	"slices"
	"testing"
)

// windowsHost is a Host on Windows whose timezone is windowsName, and which
// has /etc/timezone's files, if any, as Windows may.
func windowsHost(windowsName string, files map[string]string) Host {
	host := fakeHost(files)
	host.WindowsTimezone = func() (string, error) { return windowsName, nil }
	return host
}

// TestHostTimezoneOnWindows: on Windows the form's timezone is the Windows
// zone's IANA name by windowsZones.xml, by the name the form offers it as,
// and UTC for a zone CLDR does not know.
func TestHostTimezoneOnWindows(t *testing.T) {
	for _, test := range []struct{ windowsName, want string }{
		{"Turkey Standard Time", "Europe/Istanbul"},
		{"W. Europe Standard Time", "Europe/Berlin"},
		{"Pacific Standard Time", "America/Los_Angeles"},
		// CLDR says Asia/Calcutta, Europe/Kiev and America/Buenos_Aires;
		// the form offers their newer names.
		{"India Standard Time", "Asia/Kolkata"},
		{"FLE Standard Time", "Europe/Kyiv"},
		{"Argentina Standard Time", "America/Argentina/Buenos_Aires"},
		{"UTC", "UTC"},
		{"No Such Standard Time", "UTC"},
		// Etc/GMT+12 is a zone the form does not offer.
		{"Dateline Standard Time", "UTC"},
	} {
		t.Run(test.windowsName, func(t *testing.T) {
			if got := HostTimezone(windowsHost(test.windowsName, nil)); got != test.want {
				t.Errorf("HostTimezone(%q) = %q, want %q", test.windowsName, got, test.want)
			}
		})
	}
}

// TestHostTimezoneWithoutAWindowsName: a Windows that names no zone, or
// whose name cannot be read, gets what it got before frostroot asked
// Windows: /etc/timezone's zone, which a Windows lacks, so UTC.
func TestHostTimezoneWithoutAWindowsName(t *testing.T) {
	if got := HostTimezone(windowsHost("", nil)); got != "UTC" {
		t.Errorf("HostTimezone(empty Windows name) = %q, want UTC", got)
	}
	if got := HostTimezone(windowsHost("", map[string]string{"/etc/timezone": "Asia/Tokyo\n"})); got != "Asia/Tokyo" {
		t.Errorf("HostTimezone(empty Windows name, /etc/timezone) = %q, want Asia/Tokyo", got)
	}
	failing := fakeHost(nil)
	failing.WindowsTimezone = func() (string, error) { return "", errors.New("registry on fire") }
	if got := HostTimezone(failing); got != "UTC" {
		t.Errorf("HostTimezone(failing Windows source) = %q, want UTC", got)
	}
}

// TestEveryWindowsZoneIsOneTheFormOffers: whatever Windows zone a machine
// has, HostTimezone answers a zone the timezone question offers. The
// Windows zones whose IANA zone the form lacks under every name fall back
// to UTC, and are these: the fixed offsets CLDR names Etc/GMT+12 and so on,
// and Iceland's, Atlantic/Reykjavik, which zone1970.tab gives as
// Africa/Abidjan and CLDR not.
func TestEveryWindowsZoneIsOneTheFormOffers(t *testing.T) {
	zones, err := embeddedCLDRZones()
	if err != nil {
		t.Fatal(err)
	}
	offered := Timezones(noHost)
	wantUTC := []string{
		"Dateline Standard Time", "Greenwich Standard Time",
		"UTC+12", "UTC+13", "UTC-02", "UTC-08", "UTC-09", "UTC-11",
	}
	var fellBackToUTC []string
	for _, windowsName := range slices.Sorted(maps.Keys(zones.ianaOfWindows)) {
		got := HostTimezone(windowsHost(windowsName, nil))
		if !slices.Contains(offered, got) {
			t.Errorf("HostTimezone(%q) = %q, which the form does not offer", windowsName, got)
		}
		if got == "UTC" && windowsName != "UTC" {
			fellBackToUTC = append(fellBackToUTC, windowsName)
		}
	}
	if !slices.Equal(fellBackToUTC, wantUTC) {
		t.Errorf("Windows zones that fall back to UTC = %q, want %q", fellBackToUTC, wantUTC)
	}
	if len(zones.ianaOfWindows) < 100 {
		t.Errorf("windowsZones.xml maps %d Windows zones, want well over 100", len(zones.ianaOfWindows))
	}
}

func TestParseCLDRZonesRefusesATableWithoutZones(t *testing.T) {
	if _, err := parseCLDRZones([]byte("<supplementalData/>"), embeddedZoneAliases); err == nil {
		t.Error("parseCLDRZones accepted a windowsZones.xml that maps nothing")
	}
	if _, err := parseCLDRZones([]byte("<supplementalData"), embeddedZoneAliases); err == nil {
		t.Error("parseCLDRZones accepted a windowsZones.xml that is not XML")
	}
}
