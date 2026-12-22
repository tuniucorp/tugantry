package minimaxpricing

const Version = "minimax-public-paygo-cn-2026-08-24"

func ImageMilliCNY(successfulImages int64) (int64, bool) {
	if successfulImages < 0 || successfulImages > 4 {
		return 0, false
	}
	return successfulImages * 25, true
}

func H3GenerationMilliCNY(resolution string, inputSeconds, outputSeconds, inputImages int64) (int64, bool) {
	if inputSeconds < 0 || outputSeconds <= 0 || inputImages < 0 {
		return 0, false
	}
	rateMilli := int64(0)
	switch resolution {
	case "2K":
		rateMilli = 800
	case "768P":
		rateMilli = 500
	default:
		return 0, false
	}
	extraImages := inputImages - 5
	if extraImages < 0 {
		extraImages = 0
	}
	return (inputSeconds+outputSeconds)*rateMilli + extraImages*200, true
}
