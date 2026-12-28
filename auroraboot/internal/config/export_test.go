package config

import "time"

var DownloadFile = downloadFile

const MaxConfigDownloadSize = maxConfigDownloadSize

func SetConfigDownloadTimeout(d time.Duration) (restore func()) {
	old := configDownloadTimeout
	configDownloadTimeout = d
	return func() { configDownloadTimeout = old }
}
