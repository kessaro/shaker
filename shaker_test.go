package shaker

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/maxatome/go-testdeep/helpers/tdhttp"
	"github.com/maxatome/go-testdeep/td"
)

type methodType int

const (
	get    methodType = iota
	post   methodType = 1 * iota
	put    methodType = 2 * iota
	delete methodType = 3 * iota
)

var ErrSample = errors.New("sample error")

type emptyStructType struct{}

type endpointCall struct {
	name            string
	endpoint        string
	payload         string
	expectedStatus  int
	expectedPayload string
}

func goodHandler(ctx *Context, in *emptyStructType) error {
	return nil
}

func wrongHandlerInputCount(ctx *Context, in *emptyStructType, inn *emptyStructType) error {
	return nil
}

func TestRegisteringEndpoint(t *testing.T) {
	tests := []struct {
		name          string
		regFunc       func(*Shaker) error
		expectedError error
	}{
		{
			name: "Good signature",
			regFunc: func(s *Shaker) error {
				return s.Get("/test", goodHandler, http.StatusOK)
			},
			expectedError: nil,
		},
		{
			name: "Wrong input arguments",
			regFunc: func(s *Shaker) error {
				return s.Get("/test2", wrongHandlerInputCount, http.StatusOK)
			},
			expectedError: ErrInvalidHandlerSignature,
		},
	}

	shakerr := NewShaker(nil)

	for _, test := range tests {
		t.Run(test.name, func(tt *testing.T) {
			expected, got := test.expectedError, test.regFunc(&shakerr)
			if !errors.Is(expected, got) {
				tt.Fatalf("errors does not match : %v != %v", got, expected)
			}
		})

	}
}

func TestRouteGroups(t *testing.T) {
	shaker := NewShaker(&MappedErrors{
		ErrSample: http.StatusExpectationFailed,
	})
	api := shaker.Group("/api")
	v1 := api.Group("/v1")

	routes := []struct {
		method string
		path   string
		status int
		add    func() error
	}{
		{
			method: http.MethodGet,
			path:   "/api/v1/items",
			status: http.StatusOK,
			add:    func() error { return v1.Get("/items", func(ctx *Context) error { return nil }, http.StatusOK) },
		},
		{
			method: http.MethodPost,
			path:   "/api/v1/items",
			status: http.StatusCreated,
			add:    func() error { return v1.Post("/items", func(ctx *Context) error { return nil }, http.StatusCreated) },
		},
		{
			method: http.MethodPut,
			path:   "/api/v1/items/1",
			status: http.StatusAccepted,
			add: func() error {
				return v1.Put("/items/:id", func(ctx *Context) error { return nil }, http.StatusAccepted)
			},
		},
		{
			method: http.MethodDelete,
			path:   "/api/v1/items/1",
			status: http.StatusNoContent,
			add: func() error {
				return v1.Delete("/items/:id", func(ctx *Context) error { return nil }, http.StatusNoContent)
			},
		},
		{
			method: http.MethodGet,
			path:   "/api/v1/mapped",
			status: http.StatusExpectationFailed,
			add:    func() error { return v1.Get("/mapped", func(ctx *Context) error { return ErrSample }, http.StatusOK) },
		},
	}

	for _, route := range routes {
		if err := route.add(); err != nil {
			t.Fatalf("failed to register %s %s: %v", route.method, route.path, err)
		}
	}

	if err := v1.Get("/invalid", wrongHandlerInputCount, http.StatusOK); !errors.Is(err, ErrInvalidHandlerSignature) {
		t.Fatalf("invalid handler signature error = %v, want %v", err, ErrInvalidHandlerSignature)
	}

	for _, route := range routes {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			request := httptest.NewRequest(route.method, route.path, nil)
			response := httptest.NewRecorder()
			shaker.Handler().ServeHTTP(response, request)

			if response.Code != route.status {
				t.Errorf("status = %d, want %d", response.Code, route.status)
			}
		})
	}
}

func TestGroupAndHandlerMiddleware(t *testing.T) {
	shaker := NewShaker(nil)
	api := shaker.Group("/api")
	api.Use(func(ctx *gin.Context) {
		ctx.Header("X-Group-Middleware", "applied")
		ctx.Next()
	})

	var callOrder []string
	handlerMiddleware := func(ctx *gin.Context) {
		callOrder = append(callOrder, "handler middleware before")
		ctx.Next()
		callOrder = append(callOrder, "handler middleware after")
	}
	if err := api.Get("/items", func(ctx *Context) error {
		callOrder = append(callOrder, "handler")
		return nil
	}, http.StatusOK, handlerMiddleware); err != nil {
		t.Fatalf("failed to register handler: %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/items", nil)
	response := httptest.NewRecorder()
	shaker.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	if got := response.Header().Get("X-Group-Middleware"); got != "applied" {
		t.Errorf("group middleware header = %q, want %q", got, "applied")
	}
	if got, want := strings.Join(callOrder, ","), "handler middleware before,handler,handler middleware after"; got != want {
		t.Errorf("middleware and handler order = %q, want %q", got, want)
	}
}

func TestCallEndpoint(t *testing.T) {
	tests := []struct {
		name      string
		method    methodType
		beforeFct func(*Shaker)
		calls     []endpointCall
	}{
		{
			name:   "No input with output",
			method: get,
			beforeFct: func(skr *Shaker) {
				type Out struct {
					Var string `json:"var"`
				}

				skr.Get("/test", func(ctx *gin.Context) (Out, error) {
					return Out{Var: "test"}, nil
				}, http.StatusOK)
			},
			calls: []endpointCall{
				{
					endpoint:       "/test",
					payload:        "test",
					expectedStatus: http.StatusOK,
					expectedPayload: `{
			"var": "test"
		}`,
				},
			},
		},
		{
			name:   "Both input and output",
			method: get,
			beforeFct: func(skr *Shaker) {
				type In struct {
					Var string `uri:"var"`
					Opt string `form:"option"`
				}

				type Out struct {
					Var    string `json:"var"`
					Option string `json:"option"`
				}

				skr.Get("/test/:var", func(ctx *Context, input *In) (Out, error) {
					return Out{Var: input.Var, Option: input.Opt}, nil
				}, http.StatusOK)
			},
			calls: []endpointCall{
				{
					endpoint:       "/test/a?option=aa",
					payload:        "test",
					expectedStatus: http.StatusOK,
					expectedPayload: `
			{
				"var": "a",
				"option": "aa"
			}`,
				},
				{
					endpoint:       "/test/b?option=bb",
					payload:        "test",
					expectedStatus: http.StatusOK,
					expectedPayload: `
			{
				"var": "b",
				"option": "bb"
			}`,
				},
				{
					endpoint:       "/test/b",
					payload:        "test",
					expectedStatus: http.StatusOK,
					expectedPayload: `
				{
					"var": "b",
					"option": ""
				}`,
				},
			},
		},
		{
			name:   "Post method",
			method: post,
			beforeFct: func(skr *Shaker) {
				type In struct {
					Var string `json:"var"`
				}

				type Out struct {
					Var string `json:"var"`
				}

				skr.Post("/test", func(ctx *gin.Context, input *In) (Out, error) {
					return Out{Var: input.Var}, nil
				}, http.StatusCreated)
			},
			calls: []endpointCall{
				{
					endpoint: "/test",
					payload: `{
			"var": "abc"
		}`,
					expectedStatus: http.StatusCreated,
					expectedPayload: `
			{
				"var": "abc"
			}`,
				},
			},
		},
		{
			name:   "URI and JSON input",
			method: post,
			beforeFct: func(skr *Shaker) {
				type In struct {
					ID   string `uri:"id"`
					Name string `json:"name"`
				}

				type Out struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				}

				skr.Post("/items/:id", func(ctx *Context, input *In) (Out, error) {
					return Out{ID: input.ID, Name: input.Name}, nil
				}, http.StatusOK)
			},
			calls: []endpointCall{
				{
					endpoint:       "/items/42",
					payload:        `{"name":"widget"}`,
					expectedStatus: http.StatusOK,
					expectedPayload: `{
						"id": "42",
						"name": "widget"
					}`,
				},
			},
		},
		{
			name:   "Required URI and JSON input",
			method: post,
			beforeFct: func(skr *Shaker) {
				type In struct {
					ID   string `uri:"id" binding:"required"`
					Name string `json:"name" binding:"required"`
				}

				skr.Post("/required-items/:id", func(ctx *Context, input *In) error {
					return nil
				}, http.StatusOK)
			},
			calls: []endpointCall{
				{
					name:           "all required fields present",
					endpoint:       "/required-items/42",
					payload:        `{"name":"widget"}`,
					expectedStatus: http.StatusOK,
				},
				{
					name:           "required JSON field missing",
					endpoint:       "/required-items/42",
					payload:        `{}`,
					expectedStatus: http.StatusBadRequest,
				},
			},
		},
		{
			name:   "Malformed boolean query input",
			method: get,
			beforeFct: func(skr *Shaker) {
				type In struct {
					Enabled bool `form:"enabled"`
				}

				skr.Get("/boolean", func(ctx *Context, input *In) error {
					return nil
				}, http.StatusOK)
			},
			calls: []endpointCall{
				{
					name:           "invalid boolean",
					endpoint:       "/boolean?enabled=tru",
					expectedStatus: http.StatusBadRequest,
				},
			},
		},
		{
			name:   "Validation error",
			method: post,
			beforeFct: func(skr *Shaker) {
				type In struct {
					Var string `json:"var" binding:"required"`
				}

				type Out struct {
					Var string `json:"var"`
				}

				skr.Post("/validate", func(ctx *gin.Context, input *In) (Out, error) {
					return Out{Var: input.Var}, nil
				}, http.StatusOK)
			},
			calls: []endpointCall{
				{
					endpoint:       "/validate",
					payload:        `{}`,
					expectedStatus: http.StatusBadRequest,
					expectedPayload: `{
					"error": "Key: 'In.Var' Error:Field validation for 'Var' failed on the 'required' tag"
				}`,
				},
			},
		},
		{
			name:   "Custom error",
			method: get,
			beforeFct: func(skr *Shaker) {

				skr.Get("/sample", func(ctx *gin.Context) error {
					return ErrSample
				}, http.StatusCreated)
			},
			calls: []endpointCall{
				{
					endpoint:       "/sample",
					payload:        "test",
					expectedStatus: http.StatusExpectationFailed,
					expectedPayload: `
			{
				"error": "sample error"
			}`,
				},
			},
		},
		{
			name:   "Default error",
			method: get,
			beforeFct: func(skr *Shaker) {

				skr.Get("/defaultError", func(ctx *gin.Context) error {
					return errors.New("fancy error")
				}, http.StatusCreated)
			},
			calls: []endpointCall{
				{
					endpoint:       "/defaultError",
					payload:        "test",
					expectedStatus: http.StatusInternalServerError,
					expectedPayload: `
			{
				"error": "internal server error"
			}`,
				},
			},
		},
		{
			name:   "Validator constraints",
			method: post,
			beforeFct: func(skr *Shaker) {
				type In struct {
					Var string `json:"var" binding:"required"`
				}

				skr.Post("/validate", func(ctx *Context, in *In) error {
					return nil
				}, http.StatusOK)
			},
			calls: []endpointCall{
				{
					name:           "all is good",
					endpoint:       "/validate",
					payload:        `{"var":"ok"}`,
					expectedStatus: http.StatusOK,
				},
				{
					name:           "missing field",
					endpoint:       "/validate",
					payload:        `{}`,
					expectedStatus: http.StatusBadRequest,
				},
			},
		},
	}

	for _, test := range tests {
		shaker := NewShaker(&MappedErrors{
			ErrSample: http.StatusExpectationFailed,
		})
		testAPI := tdhttp.NewTestAPI(t, shaker.engine)
		test.beforeFct(&shaker)

		for _, call := range test.calls {
			tt := testAPI.Name(fmt.Sprintf("%s: %s", test.name, call.name))

			switch test.method {
			case get:
				tt = tt.Get(call.endpoint)
			case post:
				tt = tt.Post(call.endpoint, strings.NewReader(call.payload), "Content-Type", "application/json")
			case put:
				tt = tt.Put(call.endpoint, strings.NewReader(call.payload), "Content-Type", "application/json")
			case delete:
				tt = tt.Delete(call.endpoint, strings.NewReader(call.payload), "Content-Type", "application/json")
			}

			tt.CmpStatus(call.expectedStatus)

			if call.expectedPayload != "" {
				tt.CmpJSONBody(td.JSON(call.expectedPayload))
			}
		}
	}
}
