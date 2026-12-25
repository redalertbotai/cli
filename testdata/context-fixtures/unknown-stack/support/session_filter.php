<?php
// Synthetic session filter: name-only control signal, no framework import.
function session_filter($session) {
    return $session;
}
