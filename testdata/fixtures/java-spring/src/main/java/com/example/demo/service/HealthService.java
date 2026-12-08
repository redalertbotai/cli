package com.example.demo.service;

import com.example.demo.common.ResponseUtil;
import com.example.demo.repository.HealthRepository;
import java.util.Map;
import org.springframework.stereotype.Service;

@Service
public class HealthService {

    private final HealthRepository repository;

    public HealthService(HealthRepository repository) {
        this.repository = repository;
    }

    public Map<String, String> check() {
        return ResponseUtil.status(repository.loadStatus());
    }
}
