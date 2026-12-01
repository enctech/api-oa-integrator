package auth

import (
	"api-oa-integrator/database"
	"api-oa-integrator/logger"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/spf13/viper"
	"time"
)

func registerUser(ctx context.Context, in CreateUserRequest) (LoginResponse, error) {
	hp, err := hashPassword(in.Password)
	if err != nil {
		return LoginResponse{}, err
	}

	user, err := database.New(database.D()).CreateUser(ctx, database.CreateUserParams{
		Name:        sql.NullString{String: in.Name, Valid: true},
		Username:    sql.NullString{String: in.Username, Valid: true},
		Password:    sql.NullString{String: hp, Valid: true},
		Permissions: in.Permissions,
	})
	if err != nil {
		logger.LogData("error", fmt.Sprintf("Error register user %v", err), nil)
		return LoginResponse{}, err
	}

	userToken, refreshToken, err := issueTokens(user.Username.String, user.Permissions)
	if err != nil {
		return LoginResponse{}, err
	}

	return LoginResponse{
		UserId:       user.ID.String(),
		Username:     user.Username.String,
		Token:        userToken,
		RefreshToken: refreshToken,
	}, nil
}

// issueTokens signs a 30-day access token and a 60-day refresh token.
func issueTokens(username string, permissions []string) (string, string, error) {
	secret := []byte(viper.GetString("app.secret"))
	claims := jwt.MapClaims{
		"username":    username,
		"permissions": permissions,
		"exp":         time.Now().Add(time.Hour * 24 * 30).Unix(),
	}
	userToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(secret)
	if err != nil {
		return "", "", err
	}
	claims["isForRefresh"] = true
	claims["exp"] = time.Now().Add(time.Hour * 24 * 60).Unix()
	refreshToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(secret)
	return userToken, refreshToken, err
}

func login(ctx context.Context, in LoginRequest) (LoginResponse, error) {
	user, err := database.New(database.D()).GetUser(ctx, sql.NullString{String: in.Username, Valid: true})
	if !checkPassword(in.Password, user.Password.String) {
		return LoginResponse{}, errors.New("invalid password")
	}

	userToken, refreshToken, err := issueTokens(user.Username.String, user.Permissions)
	if err != nil {
		return LoginResponse{}, err
	}

	return LoginResponse{
		UserId:       user.ID.String(),
		Username:     user.Username.String,
		Token:        userToken,
		RefreshToken: refreshToken,
		Permissions:  user.Permissions,
	}, nil
}

func deleteUser(ctx context.Context, in uuid.UUID) error {
	_, err := database.New(database.D()).DeleteUser(ctx, in)
	return err
}

func getUsers(ctx context.Context) ([]UsersResponse, error) {
	users, err := database.New(database.D()).GetUsers(ctx)
	if err != nil {
		return nil, err
	}

	var res []UsersResponse
	for _, user := range users {
		res = append(res, UsersResponse{
			Name:        user.Name.String,
			UserId:      user.ID.String(),
			Username:    user.Username.String,
			Permissions: user.Permissions,
		})
	}

	return res, nil
}
