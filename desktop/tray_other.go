//go:build !darwin || !cgo

package main

import "github.com/jeelo-byte/tamumux/internal/api"

type nativeTray struct{}

func newNativeTray(_ *App) *nativeTray { return &nativeTray{} }

func (t *nativeTray) Update(_ api.ServiceStatus, _ bool) {}

func (t *nativeTray) Close() {}
