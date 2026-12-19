<?php

namespace App\Mcp\Servers;

use Laravel\Mcp\Server;
use Laravel\Mcp\Server\Attributes\Instructions;
use Laravel\Mcp\Server\Attributes\Name;
use Laravel\Mcp\Server\Attributes\Version;

#[Name('Billing Read Only Server')]
#[Version('0.0.1')]
#[Instructions('Instructions describing how to use the server and its features.')]
class BillingReadOnlyServer extends Server
{
    protected array $tools = [
        \App\Mcp\Tools\ListCustomersTool::class,
        \App\Mcp\Tools\GetCustomerDetailsTool::class,
        \App\Mcp\Tools\ListPaymentsTool::class,
        \App\Mcp\Tools\GetPaymentDetailsTool::class,
        \App\Mcp\Tools\DashboardSummaryTool::class,
    ];

    protected array $resources = [
        //
    ];

    protected array $prompts = [
        //
    ];
}
