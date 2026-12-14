package shaker

import (
	"errors"
	"net/http"
	"reflect"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
	"github.com/sirupsen/logrus"
)

type MappedErrors map[error]int

type Context = gin.Context
type MiddlewareFunc = gin.HandlerFunc

type Shaker struct {
	engine     *gin.Engine
	mappedErrs MappedErrors
}

type shakerGroup struct {
	router *gin.RouterGroup
	shaker *Shaker
}

func NewShaker(customErrors *MappedErrors) Shaker {
	errs := MappedErrors{
		ErrRessourceNotFound:       http.StatusNotFound,
		ErrInvalidHandlerSignature: http.StatusTeapot,
	}

	if customErrors != nil {
		for e, v := range *customErrors {
			errs[e] = v
		}
	}

	return Shaker{
		engine:     gin.New(),
		mappedErrs: errs,
	}
}

func (s *Shaker) Handler() http.Handler {
	return s.engine.Handler()
}

func (s *Shaker) Group(path string) *shakerGroup {
	return &shakerGroup{
		router: s.engine.Group(path),
		shaker: s,
	}
}

func (g *shakerGroup) Group(path string) *shakerGroup {
	return &shakerGroup{
		router: g.router.Group(path),
		shaker: g.shaker,
	}
}

func (g *shakerGroup) Use(middleware ...MiddlewareFunc) {
	g.router.Use(middleware...)
}

func (s *Shaker) Get(path string, handler interface{}, defaultStatusCode int, middleware ...MiddlewareFunc) error {
	return s.registerHandler(s.engine, http.MethodGet, path, handler, defaultStatusCode, middleware...)
}

func (s *Shaker) Post(path string, handler interface{}, defaultStatusCode int, middleware ...MiddlewareFunc) error {
	return s.registerHandler(s.engine, http.MethodPost, path, handler, defaultStatusCode, middleware...)
}

func (s *Shaker) Put(path string, handler interface{}, defaultStatusCode int, middleware ...MiddlewareFunc) error {
	return s.registerHandler(s.engine, http.MethodPut, path, handler, defaultStatusCode, middleware...)
}

func (s *Shaker) Delete(path string, handler interface{}, defaultStatusCode int, middleware ...MiddlewareFunc) error {
	return s.registerHandler(s.engine, http.MethodDelete, path, handler, defaultStatusCode, middleware...)
}

func (g *shakerGroup) Get(path string, handler interface{}, defaultStatusCode int, middleware ...MiddlewareFunc) error {
	return g.shaker.registerHandler(g.router, http.MethodGet, path, handler, defaultStatusCode, middleware...)
}

func (g *shakerGroup) Post(path string, handler interface{}, defaultStatusCode int, middleware ...MiddlewareFunc) error {
	return g.shaker.registerHandler(g.router, http.MethodPost, path, handler, defaultStatusCode, middleware...)
}

func (g *shakerGroup) Put(path string, handler interface{}, defaultStatusCode int, middleware ...MiddlewareFunc) error {
	return g.shaker.registerHandler(g.router, http.MethodPut, path, handler, defaultStatusCode, middleware...)
}

func (g *shakerGroup) Delete(path string, handler interface{}, defaultStatusCode int, middleware ...MiddlewareFunc) error {
	return g.shaker.registerHandler(g.router, http.MethodDelete, path, handler, defaultStatusCode, middleware...)
}

func (s *Shaker) registerHandler(router gin.IRoutes, method, path string, handler interface{}, defaultStatusCode int, middleware ...MiddlewareFunc) error {
	ginHandler, err := shakerFunc{
		callback:          handler,
		defaultStatusCode: defaultStatusCode,
		shaker:            s,
	}.ginize()

	if err != nil {
		return err
	}

	handlers := make(gin.HandlersChain, 0, len(middleware)+1)
	handlers = append(handlers, middleware...)
	handlers = append(handlers, ginHandler)
	router.Handle(method, path, handlers...)
	return nil
}

type shakerFunc struct {
	callback          interface{}
	defaultStatusCode int
	shaker            *Shaker
}

func (sf shakerFunc) ginize() (gin.HandlerFunc, error) {
	cbValue := reflect.ValueOf(sf.callback)
	functType := cbValue.Type()

	inputCount, outputCount := functType.NumIn(), functType.NumOut()

	// Check input and output parameters
	if inputCount > 2 || outputCount > 2 {
		logrus.Error("invalid handler signature")
		return nil, ErrInvalidHandlerSignature
	}

	// TODO: check in/out types

	var inputType reflect.Type
	if inputCount == 2 {
		inputType = functType.In(1).Elem()
	}

	return func(ctx *gin.Context) {
		var inputStruct reflect.Value
		if inputCount == 2 {
			inputStruct = reflect.New(inputType)
			bindingDest := inputStruct.Interface()
			// Bind URI values before validating the complete input struct.
			if hasUriTags(bindingDest) {
				uriParams := make(map[string][]string, len(ctx.Params))
				for _, param := range ctx.Params {
					uriParams[param.Key] = []string{param.Value}
				}
				if err := binding.MapFormWithTag(bindingDest, uriParams, "uri"); err != nil {
					handleBindingErr(ctx, err)
					return
				}
			}

			if hasQueryTags(bindingDest) {
				if err := ctx.ShouldBindQuery(bindingDest); err != nil {
					handleBindingErr(ctx, err)
					return
				}
			}

			if hasHeaderTags(bindingDest) {
				if err := ctx.ShouldBindHeader(bindingDest); err != nil {
					handleBindingErr(ctx, err)
					return
				}
			}

			if err := ctx.ShouldBind(bindingDest); err != nil {
				handleBindingErr(ctx, err)
				return
			}
		}

		inputs := []reflect.Value{
			reflect.ValueOf(ctx),
		}

		if inputCount == 2 {
			inputs = append(inputs, inputStruct)
		}

		out := cbValue.Call(inputs)

		var outputStruct any = nil
		if len(out) == 2 {
			outputStruct = out[0].Interface()
		}

		if errI := out[len(out)-1].Interface(); errI == nil {
			handleErr(ctx, &sf, nil, outputStruct)
		} else {
			handleErr(ctx, &sf, errI.(error), nil)
		}
	}, nil
}

type errorBody struct {
	Err string `json:"error"`
}

func handleBindingErr(ctx *gin.Context, err error) {
	ctx.JSON(http.StatusBadRequest, errorBody{Err: err.Error()})
}

func handleErr(ctx *gin.Context, sf *shakerFunc, err error, out any) {
	if err == nil {
		ctx.JSON(sf.defaultStatusCode, out)
		return
	}

	// validator errors should always result in a bad request response. They are
	// produced by gin's binding mechanism when the input doesn't satisfy tags
	// like `binding:"required"` or `min=...`.
	var ve validator.ValidationErrors
	if errors.As(err, &ve) {
		ctx.JSON(http.StatusBadRequest, errorBody{Err: err.Error()})
		return
	}

	// look through the mapped errors using errors.Is instead of indexing the map
	// directly with `err`. The latter can panic if `err` holds an unhashable
	// concrete type (e.g. validator.ValidationErrors).
	for mappedErr, status := range sf.shaker.mappedErrs {
		if errors.Is(err, mappedErr) {
			ctx.JSON(status, errorBody{Err: err.Error()})
			return
		}
	}

	ctx.JSON(http.StatusInternalServerError, errorBody{Err: "internal server error"})
}

// hasUriTags returns true when at least one field in the value pointed to by
// v has a `uri:"..."` struct tag. We expect v to be a pointer to struct.
func hasTag(v interface{}, tagNames ...string) bool {
	val := reflect.ValueOf(v)
	if val.Kind() != reflect.Ptr || val.Elem().Kind() != reflect.Struct {
		return false
	}
	typ := val.Elem().Type()
	for i := 0; i < typ.NumField(); i++ {
		for _, tagName := range tagNames {
			if tag := typ.Field(i).Tag.Get(tagName); tag != "" {
				return true
			}
		}
	}
	return false
}

func hasUriTags(v interface{}) bool {
	return hasTag(v, "uri")
}

func hasQueryTags(v interface{}) bool {
	return hasTag(v, "form", "query")
}

func hasHeaderTags(v interface{}) bool {
	return hasTag(v, "header")
}

func (s *Shaker) Shake() error {
	return s.engine.Run()
}
