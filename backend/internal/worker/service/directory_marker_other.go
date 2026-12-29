//go:build !linux && !darwin && !windows

package service

import "os"

func openMarkerRoot(string) (*os.File, error)                            { return nil, os.ErrInvalid }
func (*markerDirectory) openEntry(string, bool) (*os.File, error)        { return nil, os.ErrInvalid }
func (*markerDirectory) createChild(string) (*markerDirectory, error)    { return nil, os.ErrInvalid }
func readDirectoryNames(*os.File) ([]string, error)                      { return nil, os.ErrInvalid }
func syncMarkerDirectory(*os.File) error                                 { return os.ErrInvalid }
func (*markerDirectory) syncMarkerFile(*os.File, string) error           { return os.ErrInvalid }
func (*markerDirectory) publish(string, string, markerPublication) error { return os.ErrInvalid }
func (*markerDirectory) unlinkMarker(string, string) error               { return os.ErrInvalid }
func (*markerDirectory) unlinkDirectory(string) error                    { return os.ErrInvalid }
