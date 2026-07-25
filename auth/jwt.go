// Package auth xác thực JWT do Control Plane ký và ký/kiểm signed URL.
package auth

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"os"

	"github.com/golang-jwt/jwt/v5"
)

// Claims là các claim media-api quan tâm.
//
// Cameras hiện LUÔN RỖNG: Control Plane phát JWT tối giản, không có scope camera
// (quyết định có ý thức — xem plan mục "Mô hình authorization"). Trường được giữ
// sẵn để khi thêm scope không phải đổi chữ ký hàm ở mọi call site.
type Claims struct {
	Subject string
	Cameras []string
}

// Verifier kiểm tra JWT bằng public key của Control Plane.
type Verifier struct {
	key      *rsa.PublicKey
	issuer   string
	audience string
	parser   *jwt.Parser
}

// NewVerifier nạp public key RS256 từ file PEM.
func NewVerifier(pemPath, issuer, audience string) (*Verifier, error) {
	raw, err := os.ReadFile(pemPath)
	if err != nil {
		return nil, fmt.Errorf("đọc JWT public key %q: %w", pemPath, err)
	}
	key, err := jwt.ParseRSAPublicKeyFromPEM(raw)
	if err != nil {
		return nil, fmt.Errorf("parse JWT public key %q: %w", pemPath, err)
	}
	if issuer == "" || audience == "" {
		return nil, errors.New("issuer và audience bắt buộc phải đặt")
	}

	return &Verifier{
		key:      key,
		issuer:   issuer,
		audience: audience,
		parser: jwt.NewParser(
			// Chốt cứng thuật toán. Không làm vậy thì token `alg: none` hoặc token
			// HS256 ký bằng chính public key (vốn công khai) sẽ được chấp nhận —
			// lỗi alg-confusion kinh điển.
			jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
			jwt.WithIssuer(issuer),
			jwt.WithAudience(audience),
			jwt.WithExpirationRequired(),
		),
	}, nil
}

// ErrInvalidToken là lỗi chung trả cho mọi kiểu token hỏng.
//
// Cố tình không phân biệt "hết hạn" với "sai chữ ký" với "sai audience" khi trả
// về client: mỗi mức phân biệt là một bit thông tin cho kẻ dò token. Lý do chi
// tiết chỉ đi vào log phía server.
var ErrInvalidToken = errors.New("token không hợp lệ")

// Verify kiểm tra token và trả về claims.
func (v *Verifier) Verify(_ context.Context, tokenString string) (*Claims, error) {
	if tokenString == "" {
		return nil, ErrInvalidToken
	}

	var registered jwt.RegisteredClaims
	tok, err := v.parser.ParseWithClaims(tokenString, &registered,
		func(*jwt.Token) (any, error) { return v.key, nil })
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if !tok.Valid {
		return nil, ErrInvalidToken
	}

	return &Claims{Subject: registered.Subject}, nil
}
