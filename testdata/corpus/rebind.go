package examples

import "os"

func rebind(first, second string) error {
	f, err := os.Open(first)
	if err != nil {
		return err
	}
	defer f.Close()
	f, err = os.Open(second)
	_ = f
	return err
}
