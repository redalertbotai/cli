package com.example.demo.repository;

import org.springframework.stereotype.Repository;

@Repository
public class HealthRepository {

    public String loadStatus() {
        return "ok";
    }
}
