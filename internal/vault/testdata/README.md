# Telegram QR login fixtures

These two terminal/bitmap pairs were generated from the same encoder and
settings as [tdl v0.20.4](https://github.com/iyear/tdl/blob/v0.20.4/app/login/qr.go):
[`go-qrcode` at `da1b6568686e`](https://github.com/skip2/go-qrcode/blob/da1b6568686e/qrcode.go),
`qrcode.New(payload, qrcode.Medium)`, `ToSmallString(false)`, and `Bitmap()`.

For frame `i` (1 or 2), the payload is `tg://login?token=` followed by unpadded
base64url of the 32 bytes `byte(i*64+j)` for `j=0..31`. These are deterministic
synthetic bytes, not real Telegram authorization tokens. Terminal rows contain
exact upstream UTF-8 output; bitmap rows use `#` for dark modules and `.` for
light modules. No encoder dependency is added to TeleVault.
