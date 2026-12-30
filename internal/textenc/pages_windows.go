package textenc

import "golang.org/x/sys/windows"

var getOEMCP = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetOEMCP")

// ansiPage is the code page of old programs' files. A system set to UTF-8 has
// files from before, too.
func ansiPage() uint32 {
	if page := windows.GetACP(); page != 65001 {
		return page
	}
	return 1252
}

func outputPages() (oem, ansi uint32) {
	page, _, _ := getOEMCP.Call()
	if page == 65001 {
		page = 437
	}
	return uint32(page), ansiPage()
}
