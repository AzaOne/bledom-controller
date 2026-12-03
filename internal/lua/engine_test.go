package lua

import "testing"

func TestPatternLibraries(t *testing.T) {
	L := newPatternState()
	defer L.Close()
	err := L.DoString(`assert(io==nil and debug==nil and package==nil and require==nil and loadfile==nil and dofile==nil)
 for k in pairs(os) do assert(k=="date" or k=="time") end
 assert(type(os.time())=="number" and tonumber(os.date("%H"))>=0)
 assert(string.format("%d",math.floor(1.5))=="1")`)
	if err != nil {
		t.Fatal(err)
	}
}
