package pcprint

import (
	"net"
	"path/filepath"
	"strings"
)

const (
	Path         = "/pc-print/v1"
	Discovery    = "pcprint=1"
	Header       = "X-AirPrint-Client"
	Version      = "1"
	PaperHeader  = "X-AirPrint-Paper"
	CopiesHeader = "X-AirPrint-Copies"
	Port         = 8631
	MaxDocument  = 128 << 20

	PDF  = "application/pdf"
	PNG  = "image/png"
	JPEG = "image/jpeg"
)

type Host struct {
	Version      string   `json:"version"`
	Name         string   `json:"name"`
	Printer      string   `json:"printer"`
	Confirmation bool     `json:"confirmation,omitempty"`
	Enabled      bool     `json:"enabled"`
	Papers       []string `json:"papers,omitempty"`
}

func Format(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".pdf":
		return PDF
	case ".png":
		return PNG
	case ".jpg", ".jpeg":
		return JPEG
	default:
		return ""
	}
}

func ImageSuffix(format string) string {
	switch format {
	case PNG:
		return ".png"
	case JPEG:
		return ".jpg"
	default:
		return ""
	}
}

// OnLink checks whether an address belongs to a directly connected subnet.
func OnLink(ip net.IP) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		if subnet, ok := addr.(*net.IPNet); ok && subnet.Contains(ip) {
			return true
		}
	}
	return false
}
