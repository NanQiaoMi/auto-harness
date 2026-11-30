# Users API

Base URL: https://api.example.com/v1

Every request must send `Authorization: Bearer <token>`.

Rate limit: 100 requests per minute per token.

## GET /users

Returns the users visible to the token as a JSON array.

## POST /users

Creates a user. The body is `{"name": "..."}`. Returns the created user.
