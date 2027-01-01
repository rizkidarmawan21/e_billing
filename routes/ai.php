<?php

use Laravel\Mcp\Facades\Mcp;

use App\Http\Middleware\AuthenticateMcpClient;
use App\Mcp\Servers\BillingReadOnlyServer;

Mcp::web('/mcp/billing', BillingReadOnlyServer::class)
    ->middleware(AuthenticateMcpClient::class);
