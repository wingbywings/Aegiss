package evaluation

import "testing"

func TestOrdersIndependentCheck(t *testing.T) {
	a := []byte("order_id,amount\n1,10\n2,7\n2,7\n3,2\n")
	b := []byte("订单号,金额\n2,8\n3,2\n")
	merged := "order_id,amount\n1,10\n3,2\n"
	conflict := "order_id,amount,_source\n2,7,1\n2,7,1\n2,8,2\n"
	for _, tc := range []struct {
		m, c string
		ok   bool
	}{
		{merged, conflict, true}, {merged + "1,10\n", conflict, false}, {"order_id,amount\n1,10\n", conflict, false},
		{merged, conflict[:len(conflict)-6], false}, {merged, conflict[:len(conflict)-2] + "1\n", false},
		{merged, "bad\n", false}, {"order_id,amount\n1,12\n3,0\n", conflict, false},
	} {
		reason := CheckOrders([][]byte{a, b}, []byte(tc.m), []byte(tc.c), "order_id")
		if (reason == "") != tc.ok {
			t.Fatalf("%+v: %s", tc, reason)
		}
	}
}
