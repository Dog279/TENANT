//go:build !darwin

package imessage

func OpenNative(_ NativeConfig) (Backend, error) {
	return nil, errMacOnly
}
