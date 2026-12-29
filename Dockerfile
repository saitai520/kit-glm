FROM golang:1.26-alpine AS builder
RUN apk add --no-cache upx
WORKDIR /build
COPY go.mod main.go ./
COPY internal ./internal/
RUN go build -ldflags="-s -w" -o kit-glm-refresh . && upx --best kit-glm-refresh

FROM gcr.io/distroless/static:nonroot
COPY --from=builder /build/kit-glm-refresh /kit-glm-refresh
ENTRYPOINT ["/kit-glm-refresh"]
