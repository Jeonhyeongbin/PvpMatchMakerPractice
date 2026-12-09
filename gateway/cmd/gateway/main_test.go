package main

import (
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// 게이트웨이가 오류 상세를 JSON으로 바꾸려면 그 타입이 바이너리에 등록돼 있어야 한다.
// gateway 패키지의 단위 테스트는 테스트 파일이 errdetails를 직접 import해서 이 문제를 못 잡는다.
// 이 테스트는 errdetails를 import하지 않으므로, 실제 바이너리와 같은 조건에서 확인한다.
func TestErrorDetailTypesAreLinked(t *testing.T) {
	for _, name := range []protoreflect.FullName{"google.rpc.ErrorInfo", "google.rpc.BadRequest"} {
		if _, err := protoregistry.GlobalTypes.FindMessageByName(name); err != nil {
			t.Errorf("%s is not registered in the gateway binary: %v", name, err)
		}
	}
}
