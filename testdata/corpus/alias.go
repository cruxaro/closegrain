package examples

import "os"

func alias(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	other := f
	other.Close()
	f.Read(nil)
	return nil
}
