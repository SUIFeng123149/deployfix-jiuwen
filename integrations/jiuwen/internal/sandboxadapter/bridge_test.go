package sandboxadapter

import "testing"

func TestParseBridgeResponseAcceptsOnlyOneResultFrame(t *testing.T) {
	tests := []struct {
		name    string
		stdout  string
		wantErr bool
	}{
		{
			name: "noisy prefix",
			stdout: "openJiuwen startup\n" +
				`DEPLOYFIX_SANDBOX_RESULT={"ok":true,"exit_code":0,"stdout":"ok","sandboxed":true}` + "\n",
		},
		{
			name:    "missing frame",
			stdout:  "openJiuwen startup\n",
			wantErr: true,
		},
		{
			name:    "malformed frame",
			stdout:  "DEPLOYFIX_SANDBOX_RESULT=not-json\n",
			wantErr: true,
		},
		{
			name: "duplicate frame",
			stdout: `DEPLOYFIX_SANDBOX_RESULT={"ok":true,"exit_code":0,"sandboxed":true}` + "\n" +
				`DEPLOYFIX_SANDBOX_RESULT={"ok":true,"exit_code":0,"sandboxed":true}` + "\n",
			wantErr: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseBridgeResponse([]byte(test.stdout))
			if (err != nil) != test.wantErr {
				t.Fatalf("parse error = %v, wantErr=%v", err, test.wantErr)
			}
		})
	}
}
