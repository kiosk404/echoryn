package kernel

import "fmt"

// ErrInvalidService is returned by Provide when the service name is empty or
// the implementation is nil.
var ErrInvalidService = fmt.Errorf("kernel: invalid service (empty name or nil impl)")

// ErrServiceMissing reports that a required service was not provided.
func ErrServiceMissing(name string) error {
	return fmt.Errorf("kernel: service %q is missing", name)
}

// ErrDuplicateService reports that a service name is already registered.
func ErrDuplicateService(name string) error {
	return fmt.Errorf("kernel: service %q is already registered", name)
}

// ErrUnknownPlugin reports that a manifest entry references a plugin that has no
// registered factory.
func ErrUnknownPlugin(name string) error {
	return fmt.Errorf("kernel: unknown plugin %q", name)
}
