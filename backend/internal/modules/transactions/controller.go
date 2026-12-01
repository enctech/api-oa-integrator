package transactions

import (
	"api-oa-integrator/database"
	"api-oa-integrator/utils"
	"encoding/json"
	"fmt"
	"github.com/labstack/echo/v4"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type controller struct {
}

func InitController(e *echo.Group) {
	g := e.Group("transactions")
	c := controller{}
	g.GET("/logs", c.getLogs)
	g.GET("/journey", c.getJourney)
	g.GET("/oa", c.getOATransaction)
	g.GET("/oa-latest", c.getLatestOATransaction)
	g.GET("/integrator", c.getIntegratorTransactions)
}

type Response struct {
	Db string `json:"db"`
}

// getLogs godoc
//
//	@Summary		get all logs
//	@Description	To check overall system health
//	@Param			endAt	query	string	true	"Before"	Format(dateTime)
//	@Param			startAt	query	string	false	"After"		Format(dateTime)
//	@Param			filters	query	string	false	"JSON array of {target: message|level|field, key, op: contains|not_contains|eq|neq|regex|not_regex, value}, ANDed"
//	@Param			perPage	query	int		false	"PerPage"
//	@Param			page	query	int		false	"Page"
//	@Tags			transactions
//	@Accept			application/json
//	@Produce		application/json
//	@Router			/transactions/logs [get]
func (con controller) getLogs(c echo.Context) error {
	after, _ := time.Parse(time.RFC3339, c.QueryParam("startAt"))
	before, err := time.Parse(time.RFC3339, c.QueryParam("endAt"))
	if err != nil {
		before = time.Now()
	}
	perPage := 50
	if c.QueryParam("perPage") != "" {
		perPage, err = strconv.Atoi(c.QueryParam("perPage"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, "invalid perPage")
		}
	}
	page := 0
	if c.QueryParam("page") != "" {
		page, err = strconv.Atoi(c.QueryParam("page"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, "invalid page")
		}
	}

	var filters []LogFilter
	if raw := c.QueryParam("filters"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &filters); err != nil {
			return c.JSON(http.StatusBadRequest, "invalid filters")
		}
	}
	where, args, err := buildLogWhere(filters, []any{
		after.UTC().Round(time.Microsecond),
		before.UTC().Round(time.Microsecond),
	})
	if err != nil {
		return c.JSON(http.StatusBadRequest, err.Error())
	}

	ctx := c.Request().Context()
	// The count scans the whole range; run it while the page is fetched.
	var totalData int64
	countErr := make(chan error, 1)
	countArgs := args
	go func() {
		countErr <- database.D().QueryRowContext(ctx, "select count(*) from logs where "+where, countArgs...).Scan(&totalData)
	}()

	args = append(args[:len(args):len(args)], perPage, page*perPage)
	rows, err := database.D().QueryContext(ctx, fmt.Sprintf(
		"select id, level, message, fields, created_at from logs where %s order by created_at desc limit $%d offset $%d",
		where, len(args)-1, len(args),
	), args...)
	if err != nil {
		<-countErr
		return c.JSON(http.StatusBadRequest, err.Error())
	}
	defer rows.Close()

	logOutput := []LogData{}
	for rows.Next() {
		var log database.Log
		if err := rows.Scan(&log.ID, &log.Level, &log.Message, &log.Fields, &log.CreatedAt); err != nil {
			return c.JSON(http.StatusInternalServerError, err.Error())
		}
		var fields map[string]any
		if log.Fields.Valid {
			_ = json.Unmarshal(log.Fields.RawMessage, &fields)
		}
		logOutput = append(logOutput, LogData{
			ID:        log.ID.String(),
			Level:     log.Level.String,
			Message:   log.Message.String,
			Fields:    fields,
			CreatedAt: log.CreatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		<-countErr
		return c.JSON(http.StatusInternalServerError, err.Error())
	}
	if err := <-countErr; err != nil {
		return c.JSON(http.StatusBadRequest, err.Error())
	}

	out := utils.PaginationResponse[LogData]{
		Data: logOutput,
		Metadata: utils.PaginationMetadata{
			TotalData: totalData,
			Page:      int64(page),
			PerPage:   int64(perPage),
			TotalPage: int64(math.Ceil(float64(totalData) / float64(perPage))),
		},
	}

	return c.JSON(http.StatusCreated, out)
}

// getJourney godoc
//
//	@Summary		journey steps for a plate
//	@Description	Tagged log steps for each visit of lpn (S&B jobs, vendor calls, cancels, final messages), newest first, at most 2000. Group by fields.btid.
//	@Param			lpn		query	string	true	"License plate"
//	@Param			startAt	query	string	false	"After, default 7 days ago"	Format(dateTime)
//	@Param			endAt	query	string	false	"Before, default now"		Format(dateTime)
//	@Tags			transactions
//	@Produce		application/json
//	@Router			/transactions/journey [get]
func (con controller) getJourney(c echo.Context) error {
	lpn := strings.TrimSpace(c.QueryParam("lpn"))
	if lpn == "" {
		return c.JSON(http.StatusBadRequest, "lpn is required")
	}
	before, err := time.Parse(time.RFC3339, c.QueryParam("endAt"))
	if err != nil {
		before = time.Now()
	}
	after, err := time.Parse(time.RFC3339, c.QueryParam("startAt"))
	if err != nil {
		after = before.AddDate(0, 0, -7)
	}
	logs, err := database.New(database.D()).GetJourneyLogs(c.Request().Context(), database.GetJourneyLogsParams{
		Lpn:    lpn,
		After:  after.UTC(),
		Before: before.UTC(),
	})
	if err != nil {
		return c.JSON(http.StatusInternalServerError, err.Error())
	}
	out := make([]LogData, 0, len(logs))
	for _, l := range logs {
		var fields map[string]any
		_ = json.Unmarshal(l.Fields.RawMessage, &fields)
		out = append(out, LogData{ID: l.ID.String(), Level: l.Level.String, Message: l.Message.String, Fields: fields, CreatedAt: l.CreatedAt})
	}
	return c.JSON(http.StatusOK, out)
}

// getOATransaction godoc
//
//	@Summary		get all OA logs
//	@Description	To get all transactions made through OA
//	@Param			startAt		query	string	false	"Start At"	Format(dateTime)
//	@Param			endAt		query	string	true	"End At"	Format(dateTime)
//	@Param			exitLane	query	string	false	"Exit Lane"
//	@Param			entryLane	query	string	false	"Entry Lane"
//	@Param			lpn			query	string	false	"Licence Plate Number"
//	@Param			facility	query	string	false	"Facility"
//	@Param			jobid		query	string	false	"Job ID"
//	@Param			perPage		query	int		false	"PerPage"
//	@Param			page		query	int		false	"Page"
//	@Tags			transactions
//	@Accept			application/json
//	@Produce		application/json
//	@Router			/transactions/oa [get]
func (con controller) getOATransaction(c echo.Context) error {
	after, _ := time.Parse(time.RFC3339, c.QueryParam("startAt"))
	before, err := time.Parse(time.RFC3339, c.QueryParam("endAt"))
	if err != nil {
		before = time.Now()
	}
	perPage := 50
	if c.QueryParam("perPage") != "" {
		perPage, err = strconv.Atoi(c.QueryParam("perPage"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, "invalid perPage")
		}
	}
	page := 0
	if c.QueryParam("page") != "" {
		page, err = strconv.Atoi(c.QueryParam("page"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, "invalid page")
		}
	}

	var totalData int64
	countDone := make(chan struct{})
	go func() {
		defer close(countDone)
		totalData, _ = database.New(database.D()).GetOATransactionsCount(c.Request().Context(), database.GetOATransactionsCountParams{
			StartAt:   after.UTC().Round(time.Microsecond),
			EndAt:     before.UTC().Round(time.Microsecond),
			ExitLane:  c.QueryParam("exitLane"),
			EntryLane: c.QueryParam("entryLane"),
			Lpn:       c.QueryParam("lpn"),
			Facility:  c.QueryParam("facility"),
			Jobid:     c.QueryParam("jobid"),
		})
	}()

	txns, err := database.New(database.D()).GetOATransactions(c.Request().Context(), database.GetOATransactionsParams{
		StartAt:   after.UTC().Round(time.Microsecond),
		EndAt:     before.UTC().Round(time.Microsecond),
		ExitLane:  c.QueryParam("exitLane"),
		EntryLane: c.QueryParam("entryLane"),
		Lpn:       c.QueryParam("lpn"),
		Facility:  c.QueryParam("facility"),
		Jobid:     c.QueryParam("jobid"),
		Limit:     int32(perPage),
		Offset:    int32(perPage * page),
	})
	<-countDone

	var txnData []OATransaction

	for _, log := range txns {
		var extra map[string]any
		if log.Extra.Valid {
			err = json.Unmarshal(log.Extra.RawMessage, &extra)
		}
		txnData = append(txnData, OATransaction{
			ID:                    log.ID.String(),
			BusinessTransactionID: log.Businesstransactionid,
			Lpn:                   log.Lpn.String,
			Customerid:            log.Customerid.String,
			Jobid:                 log.Jobid.String,
			Facility:              log.Facility.String,
			Device:                log.Device.String,
			Extra:                 extra,
			EntryLane:             log.EntryLane.String,
			ExitLane:              log.ExitLane.String,
			UpdatedAt:             log.UpdatedAt,
			CreatedAt:             log.CreatedAt,
		})
	}

	out := utils.PaginationResponse[OATransaction]{
		Data: txnData,
		Metadata: utils.PaginationMetadata{
			TotalData: totalData,
			Page:      int64(page),
			PerPage:   int64(perPage),
			TotalPage: int64(math.Ceil(float64(totalData) / float64(perPage))),
		},
	}

	return c.JSON(http.StatusCreated, out)
}

// getLatestOATransaction godoc
//
//	@Summary		get latest update on OA logs
//	@Description	To get all latest update transactions made through OA
//	@Param			startAt	query	string	false	"Start At"	Format(dateTime)
//	@Param			endAt	query	string	true	"End At"	Format(dateTime)
//	@Param			perPage	query	int		false	"PerPage"
//	@Param			page	query	int		false	"Page"
//	@Tags			transactions
//	@Accept			application/json
//	@Produce		application/json
//	@Router			/transactions/oa-latest [get]
func (con controller) getLatestOATransaction(c echo.Context) error {
	after, _ := time.Parse(time.RFC3339, c.QueryParam("startAt"))
	before, err := time.Parse(time.RFC3339, c.QueryParam("endAt"))
	if err != nil {
		before = time.Now()
	}
	perPage := 50
	if c.QueryParam("perPage") != "" {
		perPage, err = strconv.Atoi(c.QueryParam("perPage"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, "invalid perPage")
		}
	}
	page := 0
	if c.QueryParam("page") != "" {
		page, err = strconv.Atoi(c.QueryParam("page"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, "invalid page")
		}
	}

	var totalData int64
	countDone := make(chan struct{})
	go func() {
		defer close(countDone)
		totalData, _ = database.New(database.D()).GetOATransactionsCount(c.Request().Context(), database.GetOATransactionsCountParams{
			StartAt:   after.UTC().Round(time.Microsecond),
			EndAt:     before.UTC().Round(time.Microsecond),
			ExitLane:  c.QueryParam("exitLane"),
			EntryLane: c.QueryParam("entryLane"),
			Lpn:       c.QueryParam("lpn"),
			Facility:  c.QueryParam("facility"),
			Jobid:     c.QueryParam("jobid"),
		})
	}()

	txns, err := database.New(database.D()).GetLatestOATransactions(c.Request().Context(), database.GetLatestOATransactionsParams{
		StartAt: after.UTC().Round(time.Microsecond),
		EndAt:   before.UTC().Round(time.Microsecond),
		Limit:   int32(perPage),
		Offset:  int32(page * perPage),
	})
	<-countDone

	txnData := make([]OATransaction, 0)

	for _, log := range txns {
		var extra map[string]any
		if log.Extra.Valid {
			err = json.Unmarshal(log.Extra.RawMessage, &extra)
		}
		txnData = append(txnData, OATransaction{
			ID:                    log.ID.String(),
			BusinessTransactionID: log.Businesstransactionid,
			Lpn:                   log.Lpn.String,
			Customerid:            log.Customerid.String,
			Jobid:                 log.Jobid.String,
			Facility:              log.Facility.String,
			Device:                log.Device.String,
			Extra:                 extra,
			EntryLane:             log.EntryLane.String,
			ExitLane:              log.ExitLane.String,
			UpdatedAt:             log.UpdatedAt,
			CreatedAt:             log.CreatedAt,
		})
	}

	out := utils.PaginationResponse[OATransaction]{
		Data: txnData,
		Metadata: utils.PaginationMetadata{
			TotalData: totalData,
			Page:      int64(page),
			PerPage:   int64(perPage),
			TotalPage: int64(math.Ceil(float64(totalData) / float64(perPage))),
		},
	}

	return c.JSON(http.StatusCreated, out)
}

// getIntegratorTransactions godoc
//
//	@Summary		get all OA logs
//	@Description	To get all transactions made through OA
//	@Param			lpn				query	string	false	"LPN"
//	@Param			status			query	string	false	"Status"
//	@Param			integratorName	query	string	false	"Integrator Name"
//	@Param			startAt			query	string	false	"Start At"	Format(dateTime)
//	@Param			endAt			query	string	false	"End At"	Format(dateTime)
//	@Param			perPage			query	int		false	"PerPage"
//	@Param			page			query	int		false	"Page"
//	@Tags			transactions
//	@Accept			application/json
//	@Produce		application/json
//	@Router			/transactions/integrator [get]
func (con controller) getIntegratorTransactions(c echo.Context) error {
	after, _ := time.Parse(time.RFC3339, c.QueryParam("startAt"))
	before, err := time.Parse(time.RFC3339, c.QueryParam("endAt"))
	if err != nil {
		before = time.Now()
	}
	perPage := 50
	if c.QueryParam("perPage") != "" {
		perPage, err = strconv.Atoi(c.QueryParam("perPage"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, "invalid perPage")
		}
	}
	page := 0
	if c.QueryParam("page") != "" {
		page, err = strconv.Atoi(c.QueryParam("page"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, "invalid page")
		}
	}

	var totalData int64
	countDone := make(chan struct{})
	go func() {
		defer close(countDone)
		totalData, _ = database.New(database.D()).GetIntegratorTransactionsCount(c.Request().Context(), database.GetIntegratorTransactionsCountParams{
			StartAt: after.UTC().Round(time.Microsecond),
			EndAt:   before.UTC().Round(time.Microsecond),
			Status:  c.QueryParam("status"),
			Name:    c.QueryParam("integratorName"),
			Lpn:     c.QueryParam("lpn"),
		})
	}()

	txns, err := database.New(database.D()).GetIntegratorTransactions(c.Request().Context(), database.GetIntegratorTransactionsParams{
		StartAt: after.UTC().Round(time.Microsecond),
		EndAt:   before.UTC().Round(time.Microsecond),
		Status:  c.QueryParam("status"),
		Name:    c.QueryParam("integratorName"),
		Lpn:     c.QueryParam("lpn"),
		Limit:   int32(perPage),
		Offset:  int32(perPage * page),
	})
	<-countDone

	txnData := []IntegratorTransactions{}

	for _, txn := range txns {
		var extra map[string]any
		if txn.Extra.Valid {
			err = json.Unmarshal(txn.Extra.RawMessage, &extra)
		}

		var taxData map[string]any
		if txn.TaxData.Valid {
			err = json.Unmarshal(txn.TaxData.RawMessage, &taxData)
		}

		amount, _ := strconv.ParseFloat(txn.Amount.String, 64)
		txnData = append(txnData, IntegratorTransactions{
			Id:                    txn.ID.String(),
			BusinessTransactionID: txn.BusinessTransactionID.String(),
			Lpn:                   txn.Lpn.String,
			Extra:                 extra,
			TaxData:               taxData,
			IntegratorName:        txn.IntegratorName.String,
			Status:                txn.Status.String,
			Amount:                utils.RoundMoney(amount),
			Error:                 txn.Error.String,
			UpdatedAt:             txn.UpdatedAt,
			CreatedAt:             txn.CreatedAt,
		})
	}

	out := utils.PaginationResponse[IntegratorTransactions]{
		Data: txnData,
		Metadata: utils.PaginationMetadata{
			TotalData: totalData,
			Page:      int64(page),
			PerPage:   int64(perPage),
			TotalPage: int64(math.Ceil(float64(totalData) / float64(perPage))),
		},
	}

	return c.JSON(http.StatusCreated, out)
}
