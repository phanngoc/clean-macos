package knowledge

import "fmt"

const (
	MiB uint64 = 1024 * 1024
	GiB        = 1024 * MiB
)

// Size formats bytes for people: "512 B", "3.4 MB", "12.1 GB".
func Size(bytes uint64) string {
	switch {
	case bytes >= GiB:
		return fmt.Sprintf("%.1f GB", float64(bytes)/float64(GiB))
	case bytes >= MiB:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(MiB))
	case bytes >= 1024:
		return fmt.Sprintf("%.0f KB", float64(bytes)/1024)
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}
