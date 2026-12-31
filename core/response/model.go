package response

// Response 表示统一响应外层字段。
type Response struct {
	RequestId string `json:"requestId,omitempty"`
	Code      int32  `json:"code,omitempty"`
	Msg       string `json:"msg,omitempty"`
	Status    string `json:"status,omitempty"`
}

type response struct {
	Response
	Data any `json:"data"`
}

// Page 表示分页元信息。
type Page struct {
	Count     int `json:"count"`
	PageIndex int `json:"pageIndex"`
	PageSize  int `json:"pageSize"`
}

type page struct {
	Page
	List any `json:"list"`
}

func (e *response) SetData(data any) { e.Data = data }

func (e response) Clone() Responses { return &e }

func (e *response) SetTraceID(id string) { e.RequestId = id }

func (e *response) SetMsg(s string) { e.Msg = s }

func (e *response) SetCode(code int32) { e.Code = code }

func (e *response) SetSuccess(success bool) {
	if !success {
		e.Status = "error"
	}
}
