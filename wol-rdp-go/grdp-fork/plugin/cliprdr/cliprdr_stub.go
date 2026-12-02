//go:build !windows

// cliprdr_stub.go - non-Windows stubs for the symbols cliprdr.go takes for
// granted but which upstream only defines in cliprdr_windows.go. The router
// edition never uses clipboard sync (headless login), so these are no-ops.

package cliprdr

const (
	FILE_ATTRIBUTE_DIRECTORY = 0x00000010
	CFSTR_FILECONTENTS       = "FileContents"
	CFSTR_FILEDESCRIPTORW    = "FileGroupDescriptorW"
)

type Control struct {
	hwnd uintptr
}

func (c *Control) withOpenClipboard(f func()) { f() }

func (c *Control) SendCliprdrMessage() {}

func ClipWatcher(c *CliprdrClient) {}

func EmptyClipboard() bool { return true }

func RegisterClipboardFormat(format string) uint32 { return 0 }

func SetClipboardData(formatId uint32, hmem uintptr) bool { return true }

func GetClipboardData(formatId uint32) string { return "" }

func GetFormatList(hwnd uintptr) []CliprdrFormat { return nil }

func GetFileInfo(sys interface{}) (uint32, []byte, uint32, uint32) { return 0, nil, 0, 0 }

func GetFileNames() []string { return nil }
