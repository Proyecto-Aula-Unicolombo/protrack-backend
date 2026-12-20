#!/bin/bash

PORTS=(5433 5672 15672 1025 8025 8000)

for port in "${PORTS[@]}"; do
    pids=$(sudo lsof -t -i :"$port" 2>/dev/null)
    if [ -n "$pids" ]; then
        echo "Puerto $port ocupado por PIDs: $pids"
        echo "$pids" | xargs sudo kill -9 2>/dev/null
        echo "  -> PIDs eliminados"
    else
        echo "Puerto $port libre"
    fi
done