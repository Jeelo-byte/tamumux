//go:build !windows

package integrations

func updateUserEnv(_ string, _ func(*string) (*string, error)) (bool, error) {
	return false, nil
}

func protectLocalKeyFile(_ string) error {
	return nil
}
