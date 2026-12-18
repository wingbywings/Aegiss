package main

import "github.com/wingbywings/Aegiss/internal/modelprovider"

func modelTestFailure(err error, stop string) (string, string) {
	return modelprovider.TestFailure(err, stop)
}
