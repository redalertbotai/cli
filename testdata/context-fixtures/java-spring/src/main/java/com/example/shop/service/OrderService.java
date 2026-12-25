package com.example.shop.service;

import org.springframework.stereotype.Service;

@Service
public class OrderService {

    public String describe(String id) {
        return "order " + id;
    }
}
