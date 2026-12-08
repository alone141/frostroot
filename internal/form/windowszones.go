package form

import (
	_ "embed"
	"encoding/xml"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// CLDR's tables, release 49, under the Unicode License v3; cldr/SOURCE says
// where each came from and cldr/LICENSE holds the license. windowsZones.xml
// names an IANA zone for each Windows zone; timezone.xml lists each zone's
// other names, since CLDR keeps names such as Asia/Calcutta that
// zone1970.tab, and so the form, gives as Asia/Kolkata.
var (
	//go:embed cldr/windowsZones.xml
	embeddedWindowsZones []byte
	//go:embed cldr/timezone.xml
	embeddedZoneAliases []byte
)

// worldTerritory is the territory of a Windows zone's default IANA zone in
// windowsZones.xml: "001", the world.
const worldTerritory = "001"

// cldrZones is what frostroot reads of CLDR's tables.
type cldrZones struct {
	// ianaOfWindows maps a Windows zone's name, its registry key such as
	// "Turkey Standard Time", to its default IANA zone.
	ianaOfWindows map[string]string
	// aliases maps each name of a zone to all of its names, CLDR's first.
	aliases map[string][]string
}

// embeddedCLDRZones parses the embedded tables once, on first use. It is a
// table that never changes after initialization, as CONTRIBUTING.md allows
// of package-level state: nothing replaces it, and a test reads it as
// HostTimezone does.
var embeddedCLDRZones = sync.OnceValues(func() (cldrZones, error) {
	return parseCLDRZones(embeddedWindowsZones, embeddedZoneAliases)
})

// parseCLDRZones reads windowsZones.xml and timezone.xml.
func parseCLDRZones(windowsZones, zoneAliases []byte) (cldrZones, error) {
	var windows struct {
		MapZones []struct {
			Other     string `xml:"other,attr"`
			Territory string `xml:"territory,attr"`
			Type      string `xml:"type,attr"`
		} `xml:"windowsZones>mapTimezones>mapZone"`
	}
	if err := xml.Unmarshal(windowsZones, &windows); err != nil {
		return cldrZones{}, fmt.Errorf("reading windowsZones.xml: %w", err)
	}
	zones := cldrZones{ianaOfWindows: map[string]string{}, aliases: map[string][]string{}}
	for _, mapZone := range windows.MapZones {
		if mapZone.Territory == worldTerritory && mapZone.Other != "" && mapZone.Type != "" {
			zones.ianaOfWindows[mapZone.Other] = mapZone.Type
		}
	}
	if len(zones.ianaOfWindows) == 0 {
		return cldrZones{}, errors.New("windowsZones.xml maps no Windows zone")
	}

	var bcp47 struct {
		Keys []struct {
			Name  string `xml:"name,attr"`
			Types []struct {
				Alias string `xml:"alias,attr"`
			} `xml:"type"`
		} `xml:"keyword>key"`
	}
	if err := xml.Unmarshal(zoneAliases, &bcp47); err != nil {
		return cldrZones{}, fmt.Errorf("reading timezone.xml: %w", err)
	}
	for _, key := range bcp47.Keys {
		if key.Name != "tz" {
			continue
		}
		for _, zoneType := range key.Types {
			names := strings.Fields(zoneType.Alias)
			for _, name := range names {
				zones.aliases[name] = names
			}
		}
	}
	return zones, nil
}

// ianaOfWindowsZone returns the IANA zone among offered that CLDR names for
// the Windows zone windowsName: its default zone, or another name of that
// zone when the form offers the default by a newer one. It returns "" for a
// Windows zone CLDR does not know or whose zone offered lacks under every
// name, such as the Etc/GMT+12 of "Dateline Standard Time".
func ianaOfWindowsZone(zones cldrZones, windowsName string, offered []string) string {
	iana, known := zones.ianaOfWindows[windowsName]
	if !known {
		return ""
	}
	if slices.Contains(offered, iana) {
		return iana
	}
	for _, alias := range zones.aliases[iana] {
		if slices.Contains(offered, alias) {
			return alias
		}
	}
	return ""
}
