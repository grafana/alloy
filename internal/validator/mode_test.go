package validator

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModeSet(t *testing.T) {
	tests := []struct {
		input   string
		want    Mode
		wantErr bool
	}{
		{input: "full", want: ModeFull},
		{input: "syntax", want: ModeSyntax},
		{input: "sintax", wantErr: true},
		{input: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			var m Mode
			err := m.Set(tt.input)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, m)
		})
	}
}
