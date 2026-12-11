package examples

import "os"

func loop(path string, n int, more bool) {
	for i := 0; i < n; i++ {
		f, err := os.Open(path)
		if err != nil {
			break
		}
		f.Close()
		if more {
			continue
		}
		break
	}
}
