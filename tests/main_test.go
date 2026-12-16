package tests

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/oldani/tj"
	"github.com/oldani/tj/api"
	"github.com/oldani/tj/auth"
	"github.com/oldani/tj/middleware"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/storage"
	"github.com/oldani/tj/tjtest"
)

func TestMain(m *testing.M) { tjtest.Main(m, newApp) }

type settings struct {
	tj.Settings
	Greeting string
}

func newSettings(tj.Mode) settings {
	return settings{Settings: tj.Defaults(), Greeting: "hello"}
}

var migrations = os.DirFS(filepath.Join("..", "cmd", "tj", "template", "db", "migrations"))

var frontend = fstest.MapFS{
	"index.html":           {Data: []byte("<!doctype html><title>app</title>")},
	"favicon.svg":          {Data: []byte("<svg/>")},
	"assets/app-123.js":    {Data: []byte("console.log('identity')")},
	"assets/app-123.js.br": {Data: []byte("brotli-bytes")},
	"assets/app-123.js.gz": {Data: []byte("gzip-bytes")},
	".gitkeep":             {Data: nil},
}

type greeter interface{ Greet(name string) string }

type settingsGreeter struct{ greeting string }

func (g settingsGreeter) Greet(name string) string { return g.greeting + ", " + name }

type services struct{ Greeter greeter }

func newServices(ctx context.Context) (*services, error) {
	return &services{Greeter: settingsGreeter{tj.SettingsOf[settings](ctx).Greeting}}, nil
}

func newApp() *tj.App {
	return tj.New(newSettings).Services(newServices).Migrations(migrations).Frontend(frontend).Routes(routes).Commands(commands()...).
		Jobs(testJobs...).Schedule(testSchedule...)
}

type item struct {
	Qty int `json:"qty" binding:"gte=1"`
}

type createPost struct {
	Title  string `json:"title" binding:"required,max=10"`
	Author struct {
		Name string `json:"name" binding:"required"`
	} `json:"author"`
	Items                []item `json:"items" binding:"dive"`
	Password             string `json:"password"`
	PasswordConfirmation string `json:"passwordConfirmation" binding:"eqfield=Password"`
}

type credentials struct {
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required"`
}

func routes(ctx context.Context, root *api.Router) {
	s := tj.SettingsOf[settings](ctx)
	root.Use(
		middleware.RequestID,
		middleware.Recover,
		middleware.AccessLog,
		middleware.TrustedHosts(s.HostAllowlist()),
		middleware.SecurityHeaders(s.CSP, s.Mode == tj.ModeServe),
		middleware.CORS(s.CORSOrigins),
		middleware.CSRF(s.CORSOrigins, "/hooks/"),
	)
	root.POST("/hooks/form", func(c *gin.Context) api.Response {
		return api.OK(map[string]string{"event": c.PostForm("event")})
	})
	root.POST("/form", func(c *gin.Context) api.Response {
		return api.OK(map[string]string{"event": c.PostForm("event")})
	})
	r := root.Group("/api")

	r.GET("/greeting", func(c *gin.Context) api.Response {
		return api.OK(map[string]string{"greeting": tj.SettingsOf[settings](c).Greeting})
	})
	r.GET("/greet/:name", func(c *gin.Context) api.Response {
		return api.OK(map[string]string{"greeting": tj.ServicesOf[services](c).Greeter.Greet(c.Param("name"))})
	})
	r.POST("/posts", createPostHandler)
	r.GET("/exact", func(*gin.Context) api.Response {
		return api.ResponseFunc(func(c *gin.Context) { c.Data(http.StatusOK, "application/json", exactBody) })
	})
	r.GET("/empty", func(c *gin.Context) api.Response {
		var none []string
		return api.OK(map[string]any{"items": none})
	})
	r.POST("/dupe", func(c *gin.Context) api.Response {
		for range 2 {
			if _, err := pg.Exec(c, `INSERT INTO users (email, password_hash) VALUES ('dupe@example.com', 'x')`); err != nil {
				return api.Error(err)
			}
		}
		return api.NoContent()
	})
	r.GET("/boom", func(*gin.Context) api.Response { panic("boom") })
	r.GET("/feed", func(c *gin.Context) api.Response {
		n, _ := strconv.Atoi(c.Query("n"))
		return api.Stream(func(s *api.EventStream) error {
			for i := 1; i <= n; i++ {
				data := map[string]any{"n": i, "greeting": tj.SettingsOf[settings](s).Greeting}
				if err := s.Send(api.Event{ID: strconv.Itoa(i), Name: "tick", Data: data}); err != nil {
					return err
				}
			}
			return nil
		})
	})
	r.GET("/feed/slow", func(c *gin.Context) api.Response {
		<-c.Done()
		return api.NoContent()
	})
	r.GET("/feed/abort", func(*gin.Context) api.Response {
		return api.Stream(func(s *api.EventStream) error {
			if err := s.Send(api.Event{Name: "tick"}); err != nil {
				return err
			}
			panic(http.ErrAbortHandler)
		})
	})
	r.GET("/feed/orders", func(*gin.Context) api.Response {
		return api.Stream(func(s *api.EventStream) error {
			orders, err := pg.Listen[orderChanged](s, "orders")
			if err != nil {
				return err
			}
			defer orders.Close()
			if err := s.Send(api.Event{Name: "ready"}); err != nil {
				return err
			}
			for o := range orders.C {
				if err := s.Send(api.Event{ID: strconv.Itoa(o.ID), Name: "order", Data: o}); err != nil {
					return err
				}
			}
			return orders.Err()
		})
	})
	r.GET("/feed/broken", func(*gin.Context) api.Response {
		return api.Stream(func(s *api.EventStream) error {
			if err := s.Send(api.Event{Name: "tick"}); err != nil {
				return err
			}
			return errFeedBroken
		})
	})
	r.POST("/upload", upload)
	big := r.Group("/big", api.Limit(api.Limits{Body: 3 << 20, Upload: 3 << 20, Files: 3}))
	big.POST("/upload", upload)
	big.POST("/posts", createPostHandler)
	r.GET("/files/*key", func(c *gin.Context) api.Response { return api.File(c.Param("key")[1:]) })
	r.GET("/download/*key", func(c *gin.Context) api.Response { return api.Download(c.Param("key")[1:], "report.txt") })

	r.POST("/login", func(c *gin.Context) api.Response {
		var in credentials
		if res := api.Bind(c, &in); res != nil {
			return res
		}
		id, err := auth.Attempt(c, in.Email, in.Password)
		if errors.Is(err, auth.ErrInvalidCredentials) {
			return api.Fail(api.Errors{"email": {"These credentials do not match our records."}})
		}
		if err != nil {
			return api.Error(err)
		}
		if err := auth.Login(c, id); err != nil {
			return api.Error(err)
		}
		return api.NoContent()
	})
	r.POST("/logout", func(c *gin.Context) api.Response {
		if err := auth.Logout(c); err != nil {
			return api.Error(err)
		}
		return api.NoContent()
	})
	r.POST("/token", func(c *gin.Context) api.Response {
		var in credentials
		if res := api.Bind(c, &in); res != nil {
			return res
		}
		id, err := auth.Attempt(c, in.Email, in.Password)
		if err != nil {
			return api.Abort(http.StatusUnauthorized)
		}
		tokens, err := auth.IssueTokens(c, id)
		if err != nil {
			return api.Error(err)
		}
		return api.OK(tokens)
	})
	r.POST("/refresh", func(c *gin.Context) api.Response {
		var in struct {
			RefreshToken string `json:"refreshToken" binding:"required"`
		}
		if res := api.Bind(c, &in); res != nil {
			return res
		}
		tokens, err := auth.Refresh(c, in.RefreshToken)
		if err != nil {
			return api.Error(err)
		}
		return api.OK(tokens)
	})
	r.GET("/whoami", func(c *gin.Context) api.Response {
		id, ok := auth.Identify(c)
		return api.OK(map[string]any{"signedIn": ok, "id": id})
	})

	authed := r.Group("", auth.Authenticate)
	authed.GET("/me", func(c *gin.Context) api.Response {
		return api.OK(map[string]string{"id": auth.UserID(c).String()})
	})
	authed.POST("/me/touch", func(*gin.Context) api.Response { return api.NoContent() })
	authed.GET("/me/feed", func(*gin.Context) api.Response {
		return api.Stream(func(s *api.EventStream) error {
			if err := s.Send(api.Event{Name: "me", Data: map[string]string{"id": auth.UserID(s).String()}}); err != nil {
				return err
			}
			<-s.Done()
			return nil
		})
	})
}

func ctx(t *tjtest.T) context.Context { return t.Ctx }

func createPostHandler(c *gin.Context) api.Response {
	var in createPost
	if res := api.Bind(c, &in); res != nil {
		return res
	}
	return api.Created(in)
}

func upload(c *gin.Context) api.Response {
	var in struct {
		File *api.Upload `json:"file" binding:"required"`
		Name string      `json:"name"`
	}
	if res := api.Bind(c, &in); res != nil {
		return res
	}
	key := "uploads/" + in.File.Name
	if in.Name == "random" {
		var err error
		if key, err = in.File.Store(c, "uploads"); err != nil {
			return api.Error(err)
		}
	} else if err := in.File.StoreAs(c, key); err != nil {
		return api.Error(err)
	}
	url, err := storage.URL(c, key, time.Minute)
	if err != nil {
		return api.Error(err)
	}
	return api.Created(map[string]string{"key": key, "url": url})
}
