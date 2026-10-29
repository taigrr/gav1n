//go:build !goexperiment.simd || !(amd64 || arm64)

package lf

import "github.com/taigrr/gav1n/internal/pixel"

const useSIMD = false

func filterEdge8[P pixel.Pixel](buf []P, off, pitch, fl, lim, blim, thr, bd int) {}

func filterEdge8T[P pixel.Pixel](buf []P, off, stride, fl, lim, blim, thr, bd int) {}
