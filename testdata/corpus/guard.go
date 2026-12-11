package examples

import "os"

func impossible(f *os.File, flag bool) {
	if flag {
		f.Close()
		if !flag {
			f.Read(nil)
		}
	}
}
