//go:build !darwin

package updater

import "context"

func backupBundle(_, _ string) (string, error)                     { return "", ErrWrongTarget }
func installDMG(context.Context, UpdatePlan) error                 { return ErrWrongTarget }
func exchangeBundle(context.Context, string, string, string) error { return ErrWrongTarget }
