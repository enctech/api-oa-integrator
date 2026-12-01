package middlewares

import (
	"github.com/golang-jwt/jwt/v5"
	echojwt "github.com/labstack/echo-jwt/v4"
	"github.com/labstack/echo/v4"
	"github.com/spf13/viper"
	"net/http"
	"slices"
	"strings"
)

func GuardWithJWT() echo.MiddlewareFunc {
	return echojwt.WithConfig(echojwt.Config{
		SigningKey: []byte(viper.GetString("app.secret")),
	})
}

func GuardSomePathJWT(paths []string) echo.MiddlewareFunc {
	return echojwt.WithConfig(echojwt.Config{
		SigningKey: []byte(viper.GetString("app.secret")),
		Skipper: func(c echo.Context) bool {
			for _, path := range paths {
				if strings.HasSuffix(c.Path(), path) {
					return true
				}
			}
			return false
		},
	})
}

func AdminOnlyMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			tokenString := c.Request().Header.Get("Authorization")

			token, err := jwt.Parse(strings.TrimPrefix(tokenString, "Bearer "), func(token *jwt.Token) (interface{}, error) {
				return []byte(viper.GetString("app.secret")), nil
			}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))

			if err != nil || !token.Valid {
				return c.JSON(http.StatusUnauthorized, "Unauthorized")
			}

			claims, _ := token.Claims.(jwt.MapClaims)
			permissions, _ := claims["permissions"].([]interface{})
			if !slices.Contains(permissions, "admin") {
				return c.JSON(http.StatusUnauthorized, "Unauthorized")
			}
			c.Set("username", claims["username"])
			c.Set("permissions", permissions)

			return next(c)
		}
	}
}
