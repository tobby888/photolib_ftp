package main

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows synthesizes Unix mode bits. Inspect the open handle's DACL
// instead, rejecting broad grants even when inherited from a parent.
func privateKeyAccessOK(file *os.File, _ os.FileInfo) bool {
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return false
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil {
			return false
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return false
		}
		// ACCESS_ALLOWED_ACE embeds the SID inline at SidStart.
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.IsValid() || sid.IsWellKnown(windows.WinWorldSid) || sid.IsWellKnown(windows.WinAnonymousSid) ||
			sid.IsWellKnown(windows.WinAuthenticatedUserSid) || sid.IsWellKnown(windows.WinBuiltinUsersSid) ||
			sid.IsWellKnown(windows.WinBuiltinGuestsSid) {
			return false
		}
	}
	return true
}
