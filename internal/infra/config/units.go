package config

import "time"

// Multiply 计算正整数乘积，溢出时截断为最大 int。
func Multiply(value, factor int) int {
	maxInt := int(^uint(0) >> 1)
	if value > 0 && factor > 0 && value > maxInt/factor {
		return maxInt
	}
	return value * factor
}

func Duration(value int, unit time.Duration) time.Duration {
	const maximum = time.Duration(1<<63 - 1)
	if value > 0 && unit > 0 && uint64(value) > uint64(maximum/unit) {
		return maximum
	}
	return time.Duration(value) * unit
}

func BytesMB(value int) int64 {
	const maximum = int64(1<<63 - 1)
	if value > 0 && uint64(value) > uint64(maximum>>20) {
		return maximum
	}
	return int64(value) << 20
}
