# syntax=docker/dockerfile:1
# Build context: the folder above gateway/, so the dashboard and loadtest/ are included.
#   docker build -f gateway/Dockerfile -t dev.local/gateway:v1 .
# For build + load into the cluster + deploy: gateway/deploy/deploy.sh
FROM golang:1.26-alpine AS build
# The gateway imports the load-test runner from loadtest/ (a replace in gateway/go.mod).
WORKDIR /src/gateway
COPY loadtest/go.mod /src/loadtest/
COPY gateway/go.mod gateway/go.sum ./
RUN go mod download
COPY loadtest/bench/*.go /src/loadtest/bench/
COPY gateway/*.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/gateway .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/gateway /gateway
COPY gateway-status/ /ui/
USER 65532:65532
EXPOSE 8080 8081
ENTRYPOINT ["/gateway"]
