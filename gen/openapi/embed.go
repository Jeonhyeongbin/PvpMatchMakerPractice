// Package openapi는 buf generate가 만든 OpenAPI 문서를 Go 바이너리 안에 넣어 둔다.
// 게이트웨이가 이 문서를 /openapi.json으로 내보낸다.
//
// gen/ 아래에서 이 파일만 손으로 쓴 파일이다. api.swagger.json은 buf generate가 다시 만든다.
// (go:embed는 같은 폴더나 그 아래 파일만 넣을 수 있어서 문서 옆에 둔다.)
package openapi

import _ "embed"

// Spec은 api.swagger.json의 내용이다.
//
//go:embed api.swagger.json
var Spec []byte
