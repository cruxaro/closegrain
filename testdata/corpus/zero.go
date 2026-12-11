package examples

import "os"

func nilFile() {
	var f *os.File
	f.Stat()
}
