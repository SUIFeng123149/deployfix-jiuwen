package cli

import "testing"

func TestRemoteDeployNamesSplitsAndDedupes(t *testing.T) {
	cases := []struct {
		input string
		want  []string
	}{
		{"prod-a", []string{"prod-a"}},
		{"prod-a,prod-b", []string{"prod-a", "prod-b"}},
		{" prod-a , prod-b ", []string{"prod-a", "prod-b"}},
		{"prod-a,,prod-b,prod-a", []string{"prod-a", "prod-b"}},
		{"", nil},
		{" , ", nil},
	}
	for _, testCase := range cases {
		got := remoteDeployNames(testCase.input)
		if len(got) != len(testCase.want) {
			t.Fatalf("%q：得到 %v，期望 %v", testCase.input, got, testCase.want)
		}
		for index := range testCase.want {
			if got[index] != testCase.want[index] {
				t.Fatalf("%q：得到 %v，期望 %v", testCase.input, got, testCase.want)
			}
		}
	}
}
