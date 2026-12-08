package com.example.demo.common;

import java.util.Map;

public final class ResponseUtil {

    private ResponseUtil() {
    }

    public static Map<String, String> status(String value) {
        return Map.of("status", value);
    }
}
