package recording

import "testing"

func intp(v int) *int { return &v }

func TestValidatePolicyEffectiveRetention(t *testing.T) {
	tests := []struct {
		name      string
		in        PolicyInput
		wantDays  int
		wantStore string
	}{
		{
			name:      "retentionDays chuẩn",
			in:        PolicyInput{Mode: "continuous", RetentionDays: intp(7)},
			wantDays:  7,
			wantStore: "local",
		},
		{
			name:      "custom thắng khi gửi cả hai",
			in:        PolicyInput{Mode: "continuous", RetentionDays: intp(30), CustomRetentionDays: intp(3)},
			wantDays:  3,
			wantStore: "local",
		},
		{
			name:      "storageType khác local vẫn lưu được ý định",
			in:        PolicyInput{Mode: "event", RetentionDays: intp(15), StorageType: "s3"},
			wantDays:  15,
			wantStore: "s3",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, days, err := ValidatePolicy(tc.in)
			if err != nil {
				t.Fatalf("lỗi ngoài dự kiến: %v", err)
			}
			if days != tc.wantDays {
				t.Errorf("retention hiệu lực = %d, muốn %d", days, tc.wantDays)
			}
			if got.StorageType != tc.wantStore {
				t.Errorf("storageType = %q, muốn %q", got.StorageType, tc.wantStore)
			}
		})
	}
}

func TestValidatePolicyRejects(t *testing.T) {
	tests := []struct {
		name string
		in   PolicyInput
	}{
		{"mode lạ", PolicyInput{Mode: "always", RetentionDays: intp(7)}},
		{"mode rỗng", PolicyInput{RetentionDays: intp(7)}},
		// Không có hạn lưu trữ thì expires_at là NULL và retention không bao giờ
		// dọn được camera này — đĩa đầy dần mà không có tín hiệu nào.
		{"thiếu cả hai retention", PolicyInput{Mode: "continuous"}},
		{"retentionDays ngoài enum", PolicyInput{Mode: "continuous", RetentionDays: intp(10)}},
		{"custom bằng 0", PolicyInput{Mode: "continuous", CustomRetentionDays: intp(0)}},
		{"custom âm", PolicyInput{Mode: "continuous", CustomRetentionDays: intp(-1)}},
		{"custom vượt trần", PolicyInput{Mode: "continuous", CustomRetentionDays: intp(366)}},
		{"storageType lạ", PolicyInput{Mode: "continuous", RetentionDays: intp(7), StorageType: "gdrive"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := ValidatePolicy(tc.in); err == nil {
				t.Fatalf("muốn lỗi, nhận nil")
			}
		})
	}
}

// Records quyết định cờ record gửi cho MediaMTX. event PHẢI ghi liên tục: clip
// sự kiện cắt từ segment continuous, và pre-roll chỉ tồn tại nếu đã ghi sẵn.
func TestRecordsByMode(t *testing.T) {
	for mode, want := range map[string]bool{
		"continuous": true,
		"event":      true,
		"motion":     false,
		"schedule":   false,
		"":           false,
	} {
		if got := Records(mode); got != want {
			t.Errorf("Records(%q) = %v, muốn %v", mode, got, want)
		}
	}
}
