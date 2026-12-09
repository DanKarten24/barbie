package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const polzaBalanceURL = "https://polza.ai/api/v2/balance"

const yclientsCompaniesURL = "https://api.yclients.ru/api/v1/companies?count=1"

type providerStatusError int

func (status providerStatusError) Error() string {
	return fmt.Sprintf("provider returned HTTP %d", status)
}

func providerHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func checkYClients(ctx context.Context, client *http.Client, url, partner string, reporters ...func(pilotEvent)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.yclients.v2+json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+partner)
	var report func(pilotEvent)
	if len(reporters) > 0 {
		report = reporters[0]
	}
	response, err := retryYClients(client, req, report)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return providerStatusError(response.StatusCode)
	}
	var result struct {
		Success bool `json:"success"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&result); err != nil || !result.Success {
		return errors.New("YCLIENTS did not confirm the connection")
	}
	return nil
}

func readPolzaBalance(ctx context.Context, client *http.Client, token string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, polzaBalanceURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	response, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", providerStatusError(response.StatusCode)
	}
	var result struct {
		Amount string `json:"amount"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&result); err != nil || result.Amount == "" {
		return "", errors.New("Polza.ai did not confirm the connection")
	}
	amount, err := strconv.ParseFloat(result.Amount, 64)
	if err != nil {
		return "", errors.New("Polza.ai returned an invalid balance")
	}
	return strings.ReplaceAll(strconv.FormatFloat(amount, 'f', 2, 64), ".", ",") + " ₽", nil
}

func (s credentialStore) testConnection(umnico messagingFactory, client *http.Client) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, user account) {
		ctx := r.Context()
		page := panelPage{CheckedProvider: r.PathValue("provider")}
		var err error
		switch page.CheckedProvider {
		case "umnico":
			var adapter messaging
			adapter, err = umnico(ctx, current.ID)
			if err == nil {
				err = adapter.checkConnection(ctx)
			}
		case "yclients":
			var partner string
			partner, err = s.load(ctx, current.ID, yclientsPartner)
			if err == nil {
				trace := pilotID()
				if out, ok := w.(*statusWriter); ok {
					trace = out.trace
				}
				report := yclientsAttemptReporter(s.db, current.ID, trace, "connection_check")
				err = checkYClients(ctx, client, yclientsCompaniesURL, partner, func(event pilotEvent) { report(event) })
			}
		case "polza":
			var token string
			token, err = s.load(ctx, current.ID, polzaToken)
			if err == nil {
				page.PolzaBalance, err = readPolzaBalance(ctx, client, token)
			}
		default:
			http.NotFound(w, r)
			return
		}

		var upstreamStatus providerStatusError
		switch {
		case err == nil:
			page.ConnectionOK = true
			page.ConnectionMessage = "Подключение работает"
		case errors.Is(err, sql.ErrNoRows) && page.CheckedProvider == "polza":
			page.ConnectionMessage = "Сначала сохраните API-ключ Polza.ai"
		case errors.Is(err, sql.ErrNoRows):
			page.ConnectionMessage = "Сначала сохраните токен для этой интеграции"
		case errors.As(err, &upstreamStatus) && (upstreamStatus == http.StatusUnauthorized || upstreamStatus == http.StatusForbidden):
			page.ConnectionMessage = "Сервис отклонил запрос. Проверьте токен и права доступа"
		case errors.As(err, &upstreamStatus) && upstreamStatus == http.StatusTooManyRequests:
			page.ConnectionMessage = "Слишком много запросов. Повторите проверку позже"
		default:
			page.ConnectionMessage = "Не удалось проверить подключение. Повторите попытку позже"
		}
		if !page.ConnectionOK {
			recordAlert(s.db, current.ID, page.CheckedProvider, page.ConnectionMessage)
		}
		s.renderSettings(w, r, current, user, http.StatusOK, page)
	}
}
