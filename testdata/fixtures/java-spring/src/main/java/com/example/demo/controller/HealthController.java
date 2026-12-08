package com.example.demo.controller;

import com.example.demo.common.ResponseUtil;
import com.example.demo.service.HealthService;
import java.util.Map;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class HealthController {

    private final HealthService service;

    public HealthController(HealthService service) {
        this.service = service;
    }

    @GetMapping("/health")
    public Map<String, String> health() {
        return service.check();
    }

    @GetMapping("/ready")
    public Map<String, String> ready() {
        return ResponseUtil.status("ready");
    }
}
