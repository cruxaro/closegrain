package examples

import "os"

func loopLeak(path string, n int, skip bool) {
	for i := 0; i < n; i++ {
		f, err := os.Open(path)
		if err != nil {
			break
		}
		if skip {
			_ = f
			continue
		}
		f.Close()
	}
}
