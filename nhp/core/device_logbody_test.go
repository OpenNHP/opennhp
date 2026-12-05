package core

import (
	"fmt"
	"strings"
	"testing"
)

// TestLoggableBodyHidesOtpAndRegisterBodies pins what the message-body log
// lines may show. An NHP-REG body carries a one-time password and an NHP-OTP
// body the identity it is requested for, so neither may reach a log; every
// other type keeps the body the evaluate log has always shown.
func TestLoggableBodyHidesOtpAndRegisterBodies(t *testing.T) {
	body := []byte(`{"usrId":"user@example.com","otp":"918273","usrData":{"email":"user@example.com"}}`)

	for _, headerType := range []int{NHP_OTP, NHP_REG} {
		got := loggableBody(headerType, body)
		for _, secret := range []string{"918273", "user@example.com", "usrData"} {
			if strings.Contains(got, secret) {
				t.Errorf("loggableBody(%s) = %q, which shows %q", HeaderTypeToString(headerType), got, secret)
			}
		}
		if size := fmt.Sprintf("%d bytes", len(body)); !strings.Contains(got, size) {
			t.Errorf("loggableBody(%s) = %q, want the body size (%s)", HeaderTypeToString(headerType), got, size)
		}
	}

	for _, headerType := range []int{NHP_KNK, NHP_ACK, NHP_RAK, NHP_LST} {
		if got := loggableBody(headerType, body); got != string(body) {
			t.Errorf("loggableBody(%s) = %q, want the body unchanged", HeaderTypeToString(headerType), got)
		}
	}
}
