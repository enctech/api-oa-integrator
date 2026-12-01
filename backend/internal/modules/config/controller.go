package config

import (
	"api-oa-integrator/internal/middlewares"
	"api-oa-integrator/internal/modules/integrator"
	"errors"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"net/http"
	"slices"
	"strings"
)

type controller struct {
}

func InitController(e *echo.Group) {
	g := e.Group("config")
	c := controller{}
	g.GET("/", func(c echo.Context) error {
		return c.String(http.StatusOK, "Hello, World!")
	})
	g.Use(middlewares.GuardWithJWT())
	g.POST("/snb-config", c.createSnbConfig, middlewares.AdminOnlyMiddleware())
	g.PUT("/snb-config/:id", c.updateSnbConfig, middlewares.AdminOnlyMiddleware())
	g.GET("/snb-config", c.getAllSnBConfig)
	g.GET("/snb-config/:id", c.getSnBConfig)
	g.DELETE("/snb-config/:id", c.deleteSnbConfig, middlewares.AdminOnlyMiddleware())

	g.GET("/integrators", c.getIntegrators)
	g.GET("/integrator-config", c.getIntegratorConfigs)
	g.GET("/integrator-config/:id", c.getIntegratorConfig)
	g.POST("/integrator-config", c.createIntegratorConfig, middlewares.AdminOnlyMiddleware())
	g.PUT("/integrator-config/:id", c.updateIntegratorConfig, middlewares.AdminOnlyMiddleware())
	g.DELETE("/integrator-config/:id", c.deleteIntegratorConfig, middlewares.AdminOnlyMiddleware())
}

// createSnbConfig godoc
//
//	@Summary		Create config for snb
//	@Description	Create configuration required for OA to works.
//	@Tags			config
//	@Accept			application/json
//	@Produce		application/json
//	@Param			request	body	SnbConfig	false	"Request Body"
//	@Security		Bearer
//	@Router			/config/snb-config [post]
func (con controller) createSnbConfig(c echo.Context) error {
	req := new(SnbConfig)
	if err := c.Bind(req); err != nil {
		return c.String(http.StatusBadRequest, err.Error())
	}
	user, err := createSnbConfig(c.Request().Context(), *req)
	if err != nil {
		return c.String(http.StatusBadRequest, "")
	}
	return c.JSON(http.StatusCreated, user)
}

// updateSnbConfig godoc
//
//	@Summary		Update config for snb
//	@Description	Update configuration required for OA to works.
//	@Tags			config
//	@Accept			application/json
//	@Produce		application/json
//	@Param			request	body	SnbConfig	false	"Request Body"
//	@Param			id		path	string		true	"Id"
//	@Security		Bearer
//	@Router			/config/snb-config/{id} [put]
func (con controller) updateSnbConfig(c echo.Context) error {
	req := new(SnbConfig)
	if err := c.Bind(req); err != nil {
		return c.String(http.StatusBadRequest, err.Error())
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return c.String(http.StatusBadRequest, "Invalid id")
	}
	user, err := updateSnbConfig(c.Request().Context(), id, *req)
	if err != nil {
		return c.String(http.StatusBadRequest, "")
	}
	return c.JSON(http.StatusCreated, user)
}

// getAllSnBConfig godoc
//
//	@Summary		Get all config for snb
//	@Description	Get all configuration required for OA to works.
//	@Tags			config
//	@Accept			application/json
//	@Produce		application/json
//	@Security		Bearer
//	@Router			/config/snb-config [get]
func (con controller) getAllSnBConfig(c echo.Context) error {
	out, err := getAllSnbConfig(c.Request().Context())
	if err != nil {
		return c.String(http.StatusBadRequest, "")
	}
	return c.JSON(http.StatusOK, out)
}

// getSnBConfig godoc
//
//	@Summary		Get config for snb
//	@Description	Get configuration required for OA to works.
//	@Tags			config
//	@Accept			application/json
//	@Produce		application/json
//	@Param			id	path	string	true	"Id"
//	@Security		Bearer
//	@Router			/config/snb-config/{id} [get]
func (con controller) getSnBConfig(c echo.Context) error {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return c.String(http.StatusBadRequest, "Invalid id")
	}
	config, err := getSnbConfig(c.Request().Context(), id)
	if err != nil {
		return c.String(http.StatusBadRequest, "")
	}
	return c.JSON(http.StatusOK, config)
}

// deleteSnbConfig godoc
//
//	@Summary		Delete config for snb
//	@Description	Delete configuration required for OA to works.
//	@Tags			config
//	@Accept			application/json
//	@Produce		application/json
//	@Param			id	path	string	true	"Id"
//	@Security		Bearer
//	@Router			/config/snb-config/{id} [delete]
func (con controller) deleteSnbConfig(c echo.Context) error {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return c.String(http.StatusBadRequest, "Invalid id")
	}
	err = deleteSnbConfig(c.Request().Context(), id)
	if err != nil {
		return c.String(http.StatusBadRequest, "")
	}
	return c.JSON(http.StatusOK, "deleted")
}

// getIntegrators godoc
//
//	@Summary		Get integrators name
//	@Description	Get integrators that will be used in integrator config
//	@Tags			config
//	@Accept			application/json
//	@Produce		application/json
//	@Security		Bearer
//	@Router			/config/integrators [get]
func (con controller) getIntegrators(c echo.Context) error {
	return c.JSON(http.StatusOK, integrator.Integrators)
}

// getIntegratorConfigs godoc
//
//	@Summary		Get configs for all integrator
//	@Description	Get configurations for all integrators
//	@Tags			config
//	@Accept			application/json
//	@Produce		application/json
//	@Security		Bearer
//	@Router			/config/integrator-config [get]
func (con controller) getIntegratorConfigs(c echo.Context) error {
	config, err := getIntegratorConfigs(c.Request().Context())
	if err != nil {
		return c.String(http.StatusBadRequest, "")
	}
	return c.JSON(http.StatusOK, config)
}

// getIntegratorConfig godoc
//
//	@Summary		Get config for specific integrator
//	@Description	Get configuration for a specific integrator
//	@Tags			config
//	@Accept			application/json
//	@Produce		application/json
//	@Security		Bearer
//	@Param			id	path	string	true	"Id"
//	@Router			/config/integrator-config/{id} [get]
func (con controller) getIntegratorConfig(c echo.Context) error {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return c.String(http.StatusBadRequest, "Invalid id")
	}
	config, err := getIntegratorConfig(c.Request().Context(), id)
	if err != nil {
		return c.String(http.StatusBadRequest, "")
	}
	return c.JSON(http.StatusOK, config)
}

// createIntegratorConfig godoc
//
//	@Summary		Create config for integrator
//	@Description	Create configuration required for OA to send data to integrator.
//	@Tags			config
//	@Accept			application/json
//	@Produce		application/json
//	@Param			request	body	IntegratorConfig	false	"Request Body"
//	@Security		Bearer
//	@Router			/config/integrator-config [post]
func (con controller) createIntegratorConfig(c echo.Context) error {
	req := new(IntegratorConfig)
	err := c.Bind(req)
	if err != nil {
		return c.String(http.StatusBadRequest, err.Error())
	}
	if !slices.Contains(integrator.Integrators, req.IntegratorName) {
		return c.String(http.StatusBadRequest, "Vendor is required")
	}
	configs, err := createIntegratorConfig(c.Request().Context(), *req)
	if err != nil {
		if strings.Contains(err.Error(), "violates unique constraint \"integrator_config_name_key\"") {
			return c.String(http.StatusBadRequest, "Name already exist")
		}
		return c.String(http.StatusBadRequest, err.Error())
	}
	return c.JSON(http.StatusCreated, configs)
}

// updateIntegratorConfig godoc
//
//	@Summary		Create config for integrator
//	@Description	Create configuration required for OA to send data to integrator.
//	@Tags			config
//	@Accept			application/json
//	@Produce		application/json
//	@Security		Bearer
//	@Param			id		path	string				true	"Id"
//	@Param			request	body	IntegratorConfig	false	"Request Body"
//	@Router			/config/integrator-config/{id} [put]
func (con controller) updateIntegratorConfig(c echo.Context) error {
	req := new(IntegratorConfig)
	if err := c.Bind(req); err != nil {
		return c.String(http.StatusBadRequest, err.Error())
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return c.String(http.StatusBadRequest, "Invalid id")
	}
	configs, err := updateIntegratorConfig(c.Request().Context(), id, *req)
	if err != nil {
		return c.String(http.StatusBadRequest, "")
	}
	return c.JSON(http.StatusCreated, configs)
}

// deleteIntegratorConfig godoc
//
//	@Summary		Delete config for integrator
//	@Description	Create configuration required for OA to send data to integrator.
//	@Tags			config
//	@Accept			application/json
//	@Produce		application/json
//	@Security		Bearer
//	@Param			id	path	string	true	"Id"
//	@Router			/config/integrator-config/{id} [delete]
func (con controller) deleteIntegratorConfig(c echo.Context) error {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return c.String(http.StatusBadRequest, "Invalid id")
	}
	if err := deleteIntegratorConfig(c.Request().Context(), id); err != nil {
		if errors.Is(err, ErrIntegratorConfigNotFound) {
			return c.String(http.StatusNotFound, "Integrator config not found")
		}
		return c.String(http.StatusBadRequest, err.Error())
	}
	return c.JSON(http.StatusOK, "deleted")
}
