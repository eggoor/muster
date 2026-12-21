//go:build !windows && !darwin

package browser

func openCommand(url string) (string, []string) {
	return "xdg-open", []string{url}
}
