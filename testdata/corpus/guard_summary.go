package examples

import "os"

func maybeClose(f *os.File, flag bool) {
	if flag {
		f.Close()
	}
}

func afterHelper(f *os.File, flag bool) {
	maybeClose(f, flag)
	f.Read(nil)
}
