package com.example.shop.advice;

import org.springframework.web.bind.annotation.ControllerAdvice;
import org.springframework.web.bind.annotation.ExceptionHandler;

@ControllerAdvice
public class GlobalErrorAdvice {

    @ExceptionHandler(IllegalArgumentException.class)
    public String badRequest(IllegalArgumentException ex) {
        return "bad request";
    }
}
