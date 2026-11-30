package server

import "context"

type fakeHealthChecker struct {
	err error
}

func (fake fakeHealthChecker) Check(context.Context) error {
	return fake.err
}
