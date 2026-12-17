package store

import (
	"golang.org/x/sys/windows"
	"unsafe"
)

const ProtectedStorage = true

func transform(b []byte, encrypt bool) ([]byte, error) {
	if len(b) == 0 {
		return nil, ErrProtection
	}
	in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
	var out windows.DataBlob
	var err error
	if encrypt {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, ErrProtection
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	data := unsafe.Slice(out.Data, out.Size)
	defer clear(data)
	return append([]byte(nil), data...), nil
}
