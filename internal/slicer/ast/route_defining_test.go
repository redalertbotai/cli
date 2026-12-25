package ast

import (
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestRouteDefiningJavaControllerAndClients(t *testing.T) {
	controller := []byte(`package com.acme.entrypoint.backoffice;

import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/v1/backoffice")
public class BackofficeController {
    @GetMapping("/items")
    public String list() { return ""; }
}
`)
	got, err := Extract("src/main/java/com/acme/entrypoint/backoffice/BackofficeController.java", controller)
	if err != nil {
		t.Fatalf("Extract controller: %v", err)
	}
	if !got.RouteDefining || got.Role != domain.RoleEntrypoint {
		t.Fatalf("controller = role=%q routeDefining=%t, want entrypoint/true", got.Role, got.RouteDefining)
	}

	gateway := []byte(`package com.acme.infra.gateway.mcp;

import org.springframework.stereotype.Service;

@Service
public class McpRuntimeConfigGatewayImpl {
    private static final String CONFIG_PATH = "/internal/v1/config";
    public String configPath() { return CONFIG_PATH; }
}
`)
	got, err = Extract("src/main/java/com/acme/infra/gateway/mcp/McpRuntimeConfigGatewayImpl.java", gateway)
	if err != nil {
		t.Fatalf("Extract gateway: %v", err)
	}
	if got.RouteDefining {
		t.Fatalf("gateway with URL literal must not define routes: %+v", got)
	}
	if got.Role == domain.RoleEntrypoint {
		t.Fatalf("gateway role = entrypoint, want service/shared")
	}

	feign := []byte(`package com.acme.infra.client;

import org.springframework.cloud.openfeign.FeignClient;
import org.springframework.web.bind.annotation.GetMapping;

@FeignClient(name = "mcp")
public interface McpClient {
    @GetMapping("/internal/v1/config")
    String config();
}
`)
	got, err = Extract("src/main/java/com/acme/infra/client/McpClient.java", feign)
	if err != nil {
		t.Fatalf("Extract feign: %v", err)
	}
	if got.RouteDefining {
		t.Fatalf("feign client must not define server routes: %+v", got)
	}
	if got.Role == domain.RoleEntrypoint {
		t.Fatalf("feign client role = entrypoint, want client/service role")
	}
}

func TestRouteDefiningPythonRoutesAndClients(t *testing.T) {
	route := []byte(`from fastapi import FastAPI
app = FastAPI()

@app.get("/users")
def list_users():
    return []
`)
	got, err := Extract("app/web/users.py", route)
	if err != nil {
		t.Fatalf("Extract route: %v", err)
	}
	if !got.RouteDefining || got.Role != domain.RoleEntrypoint {
		t.Fatalf("python route = role=%q routeDefining=%t, want entrypoint/true", got.Role, got.RouteDefining)
	}

	middleware := []byte(`@app.middleware("http")
async def add_header(request, call_next):
    return await call_next(request)
`)
	got, err = Extract("app/web/middleware.py", middleware)
	if err != nil {
		t.Fatalf("Extract middleware: %v", err)
	}
	if got.RouteDefining || got.Role == domain.RoleEntrypoint {
		t.Fatalf("middleware must not be a route definer: role=%q routeDefining=%t", got.Role, got.RouteDefining)
	}

	client := []byte(`import requests

def fetch_config():
    return requests.get("/internal/v1/config")
`)
	got, err = Extract("app/client/mcp_client.py", client)
	if err != nil {
		t.Fatalf("Extract client: %v", err)
	}
	if got.RouteDefining {
		t.Fatalf("python HTTP client with URL literal must not define routes: %+v", got)
	}

	django := []byte(`from django.urls import path
urlpatterns = [path("/health", view)]
`)
	got, err = Extract("app/urls.py", django)
	if err != nil {
		t.Fatalf("Extract django: %v", err)
	}
	if !got.RouteDefining {
		t.Fatalf("django urlpatterns path() must define routes: %+v", got)
	}
}

func TestRouteDefiningJavaScriptRoutesAndClients(t *testing.T) {
	router := []byte(`import express from "express";
const router = express.Router();
router.get("/v1/backoffice", listItems);
`)
	got, err := Extract("src/wiring/backoffice-router.ts", router)
	if err != nil {
		t.Fatalf("Extract router: %v", err)
	}
	if !got.RouteDefining {
		t.Fatalf("express router registration must define routes: %+v", got)
	}

	appUse := []byte(`import express from "express";
const app = express();
app.use("/internal/v1", authenticate);
`)
	got, err = Extract("src/wiring/app.ts", appUse)
	if err != nil {
		t.Fatalf("Extract app.use: %v", err)
	}
	if !got.RouteDefining {
		t.Fatalf("app.use with route prefix must define routes: %+v", got)
	}

	client := []byte(`import axios from "axios";
const apiClient = axios.create();
apiClient.get("/internal/v1/config");
`)
	got, err = Extract("src/services/mcp.ts", client)
	if err != nil {
		t.Fatalf("Extract axios client: %v", err)
	}
	if got.RouteDefining {
		t.Fatalf("axios client with URL literal must not define routes: %+v", got)
	}

	nest := []byte(`import { Controller, Get } from "@nestjs/common";

@Controller("users")
export class UsersController {
  @Get()
  findAll() { return []; }
}
`)
	got, err = Extract("src/wiring/users.ts", nest)
	if err != nil {
		t.Fatalf("Extract nest controller: %v", err)
	}
	if !got.RouteDefining {
		t.Fatalf("nest route decorators must define routes: %+v", got)
	}

	nextRoute := []byte(`import { NextResponse } from "next/server";
export async function GET() { return NextResponse.json({}); }
`)
	got, err = Extract("src/wiring/route-handler.ts", nextRoute)
	if err != nil {
		t.Fatalf("Extract next handler: %v", err)
	}
	if !got.RouteDefining {
		t.Fatalf("exported GET route handler must define routes: %+v", got)
	}

	clientNamedApp := []byte(`import axios from "axios";
const app = axios.create();
app.get("/internal/v1/config");
`)
	got, err = Extract("src/services/client.ts", clientNamedApp)
	if err != nil {
		t.Fatalf("Extract axios client named app: %v", err)
	}
	if got.RouteDefining || got.Role == domain.RoleEntrypoint {
		t.Fatalf("axios client named app must not define routes: role=%q routeDefining=%t", got.Role, got.RouteDefining)
	}
}

func TestRouteDefiningGoRoutesAndClients(t *testing.T) {
	server := []byte(`package router

import "net/http"

func Register(mux *http.ServeMux) {
	http.HandleFunc("/v1/backoffice/items", nil)
	mux.HandleFunc("/health", nil)
}
`)
	got, err := Extract("internal/wiring/routes.go", server)
	if err != nil {
		t.Fatalf("Extract go server: %v", err)
	}
	if !got.RouteDefining {
		t.Fatalf("http.HandleFunc must define routes: %+v", got)
	}

	ginLike := []byte(`package router

func Register(router *gin.Engine) {
	router.GET("/v1/backoffice", handler)
	router.Group("/internal/v1")
}
`)
	got, err = Extract("internal/wiring/gin_routes.go", ginLike)
	if err != nil {
		t.Fatalf("Extract go gin: %v", err)
	}
	if !got.RouteDefining {
		t.Fatalf("router.GET/Group must define routes: %+v", got)
	}

	client := []byte(`package mcp

import "net/http"

func fetch() {
	http.Get("/internal/v1/config")
	client.Get("/internal/v1/config", nil)
}
`)
	got, err = Extract("internal/gateway/mcp/client.go", client)
	if err != nil {
		t.Fatalf("Extract go client: %v", err)
	}
	if got.RouteDefining {
		t.Fatalf("http/client.Get must not define routes: %+v", got)
	}
	if got.Role == domain.RoleEntrypoint {
		t.Fatalf("go client importing net/http must not be promoted to entrypoint: %+v", got)
	}
}
