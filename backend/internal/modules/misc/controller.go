package misc

import (
	"api-oa-integrator/database"
	"api-oa-integrator/internal/modules/oa"
	"api-oa-integrator/logger"
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
)

type controller struct {
}

func InitController(e *echo.Group) {
	g := e.Group("misc")
	c := controller{}
	g.GET("/", c.getData)
	g.GET("/integrator", c.getIntegratorStatus)
}

// getData godoc
//
//	@Summary		Get all misc data used in homepage
//	@Description	Get all misc data used in homepage
//	@Tags		 misc
//	@Accept			application/json
//	@Produce		application/json
//	@Param			startAt	query	string	false	"Start At"	Format(dateTime)
//	@Param			endAt	query	string	true	"End At"	Format(dateTime)
//	@Router			/misc/ [get]
func (con controller) getData(c echo.Context) error {
	after, _ := time.Parse(time.RFC3339, c.QueryParam("startAt"))
	before, err := time.Parse(time.RFC3339, c.QueryParam("endAt"))
	if err != nil {
		before = time.Now()
	}

	ctx, q := c.Request().Context(), database.New(database.D())
	startAt, endAt := after.UTC().Round(time.Microsecond), before.UTC().Round(time.Microsecond)

	// Three independent aggregates: run them together.
	var totalIn, totalOut int64
	var totalPayment string
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		totalIn, _ = q.GetOAEntryTransactions(ctx, database.GetOAEntryTransactionsParams{StartAt: startAt, EndAt: endAt})
	}()
	go func() {
		defer wg.Done()
		totalOut, _ = q.GetOAExitTransactions(ctx, database.GetOAExitTransactionsParams{StartAt: startAt, EndAt: endAt})
	}()
	go func() {
		defer wg.Done()
		totalPayment, _ = q.GetTotalTransactionAmount(ctx, database.GetTotalTransactionAmountParams{Status: "success", StartAt: startAt, EndAt: endAt})
	}()
	wg.Wait()
	payment, err := strconv.ParseFloat(totalPayment, 64)
	out := map[string]any{
		"totalPayment": payment,
		"totalIn":      totalIn,
		"totalOut":     totalOut,
	}

	return c.JSON(http.StatusOK, out)
}

// getIntegratorStatus godoc
//
//	@Summary		Get all integrator status
//	@Description	Get all integrator status
//	@Tags		 misc
//	@Accept			application/json
//	@Produce		application/json
//	@Router			/misc/integrator [get]
func (con controller) getIntegratorStatus(c echo.Context) error {
	var snbStatus, integratorsStatus []map[string]any
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); snbStatus = getAllSnBStatus(c.Request().Context()) }()
	go func() { defer wg.Done(); integratorsStatus = getAllIntegratorStatus(c.Request().Context()) }()
	wg.Wait()
	out := map[string]any{
		"snb":         snbStatus,
		"integrators": integratorsStatus,
	}

	return c.JSON(http.StatusOK, out)
}

func getAllSnBStatus(ctx context.Context) []map[string]any {
	var out []map[string]any
	configs, err := database.New(database.D()).GetAllSnbConfig(ctx)
	if err != nil {
		return out
	}

	// Each check can take its full timeout, so run them together.
	statuses := make([]string, len(configs))
	var wg sync.WaitGroup
	for i, config := range configs {
		if len(config.Facility) == 0 || len(config.Device) == 0 {
			continue
		}
		wg.Add(1)
		go func(i int, facility, device string) {
			defer wg.Done()
			statuses[i] = "up"
			if oa.CheckSystemAvailability(facility, device) != nil {
				statuses[i] = "down"
			}
		}(i, config.Facility[0], config.Device[0])
	}
	wg.Wait()

	for i, config := range configs {
		if statuses[i] == "" {
			continue
		}
		oaStatus := statuses[i]
		for _, facility := range config.Facility {
			out = append(out, map[string]any{
				"facility": facility,
				"status":   oaStatus,
			})
		}
	}

	return out
}

func getAllIntegratorStatus(ctx context.Context) []map[string]any {
	var out []map[string]any
	configs, err := database.New(database.D()).GetIntegratorConfigs(ctx)
	if err != nil {
		return out
	}

	statuses := make([]string, len(configs))
	var wg sync.WaitGroup
	for i, config := range configs {
		if config.Url.String == "" {
			continue
		}
		wg.Add(1)
		go func(i int, url string, insecure bool) {
			defer wg.Done()
			statuses[i] = "up"
			if err := ping(url, insecure); err != nil {
				logger.LogData("error", fmt.Sprintf("fail to ping %v %v", err, url), nil)
				statuses[i] = "down"
			}
		}(i, config.Url.String, config.InsecureSkipVerify.Bool)
	}
	wg.Wait()

	for i, config := range configs {
		if statuses[i] == "" {
			continue
		}
		out = append(out, map[string]any{
			"integrator": config.DisplayName.String,
			"status":     statuses[i],
		})
	}

	return out
}

// Shared so each status poll reuses connections instead of leaking a
// fresh transport per integrator.
var (
	pingClient         = &http.Client{Timeout: 10 * time.Second}
	insecurePingClient = &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
	}
)

func ping(domain string, insecure bool) error {
	client := pingClient
	if insecure {
		client = insecurePingClient
	}

	req, err := http.NewRequest("HEAD", domain, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
