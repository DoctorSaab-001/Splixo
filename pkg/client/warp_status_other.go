//go:build !windows

package client

func detectCloudflareWARPComponents() (bool, bool, bool, error) {
	return false, false, false, nil
}

func queryCloudflareWARPStatus() (bool, bool, bool, error) {
	return false, false, false, nil
}
