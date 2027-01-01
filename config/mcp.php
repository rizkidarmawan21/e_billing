<?php

return [
    'enabled' => (bool) env('MCP_ENABLED', false),
    'rate_limit' => (int) env('MCP_RATE_LIMIT_PER_MINUTE', 60),
    'allowed_ips' => array_values(array_filter(array_map('trim', explode(',', env('MCP_ALLOWED_IPS', ''))))),
];
