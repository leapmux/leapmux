package developertools

import (
	"context"
	"encoding/xml"
	"errors"
	"os/exec"
)

func installationIdentity(ctx context.Context) (string, error) {
	data, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-a", "-d", "1", "-r", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return "", err
	}
	var registry struct {
		Records []struct {
			Entries []struct {
				XMLName xml.Name
				Value   string `xml:",chardata"`
			} `xml:",any"`
		} `xml:"array>dict"`
	}
	if err := xml.Unmarshal(data, &registry); err != nil {
		return "", err
	}
	for _, record := range registry.Records {
		for i, entry := range record.Entries {
			if entry.XMLName.Local == "key" && entry.Value == "IOPlatformUUID" && i+1 < len(record.Entries) && record.Entries[i+1].XMLName.Local == "string" {
				return record.Entries[i+1].Value, nil
			}
		}
	}
	return "", errors.New("the OS did not return the platform UUID")
}
