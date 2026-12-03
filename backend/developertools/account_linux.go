package developertools

import (
	"context"
	"os"
	"strings"
)

func installationIdentity(_ context.Context) (string, error) {
	data, err := os.ReadFile("/etc/machine-id")
	return strings.TrimSpace(string(data)), err
}
