<?php

declare(strict_types=1);

namespace Litebackup\Integrations\Symfony;

use Litebackup\Durability;
use Litebackup\Internal\BackupRegistration;
use Symfony\Component\Config\Definition\Configurator\DefinitionConfigurator;
use Symfony\Component\Console\ConsoleEvents;
use Symfony\Component\DependencyInjection\ContainerBuilder;
use Symfony\Component\DependencyInjection\Loader\Configurator\ContainerConfigurator;

use function Symfony\Component\DependencyInjection\Loader\Configurator\param;
use function Symfony\Component\DependencyInjection\Loader\Configurator\service;

use Symfony\Component\HttpKernel\Bundle\AbstractBundle;
use Symfony\Component\HttpKernel\KernelEvents;

/**
 * Registers continuous backups of a Symfony app's SQLite databases, the
 * Doctrine DBAL connections litebackup.connections names:
 *
 *   litebackup:
 *       connections:
 *           default: ~
 *           queue: { name: app/queue.sqlite }
 *
 * Each connection's options are backups->start()'s: name, prefix,
 * exclude, maximum_local_databases, offload_durability, and
 * offload_rollback_journal. The client takes api_key, session, socket_path,
 * and binary_path from litebackup too. enabled is false in the test
 * environment and true otherwise.
 *
 * Registration happens in bin/console litebackup:start, to run on every
 * deploy, and once in each messenger:consume worker before it consumes.
 * HTTP requests, cache:clear, doctrine:migrations:migrate, and other
 * commands never register.
 *
 * acquire names databases to acquire, in order, before the app opens
 * them, and drain_on_shutdown (false by default) drains the session when
 * the outermost console command terminates; see SessionHooks:
 *
 *   litebackup:
 *       acquire:
 *           app/main.sqlite: '%kernel.project_dir%/var/app.sqlite'
 *
 * PHP-FPM and other servers stopped with a signal run no PHP at shutdown,
 * so run them under litebackup run instead of draining.
 */
final class LitebackupBundle extends AbstractBundle
{
    public function getPath(): string
    {
        return __DIR__;
    }

    public function configure(DefinitionConfigurator $definition): void
    {
        $root = $definition->rootNode();
        $settings = $root->children();
        $settings->booleanNode('enabled')->defaultNull();
        $settings->arrayNode('acquire')
            ->useAttributeAsKey('name')
            ->normalizeKeys(false)
            ->scalarPrototype();
        $settings->booleanNode('drain_on_shutdown')->defaultFalse();
        $connection = $settings->arrayNode('connections')
            ->useAttributeAsKey('connection')
            ->arrayPrototype()
            ->children();
        $connection->scalarNode('name');
        $connection->scalarNode('prefix');
        $connection->arrayNode('exclude')->scalarPrototype();
        $connection->integerNode('maximum_local_databases');
        $connection->enumNode('offload_durability')->values([Durability::Server->value, Durability::Bucket->value]);
        $connection->booleanNode('offload_rollback_journal');
        foreach (BackupRegistration::CLIENT_KEYS as $clientKey) {
            $settings->scalarNode($clientKey)->defaultNull();
        }
    }

    /** @param array<array-key, mixed> $config */
    public function loadExtension(array $config, ContainerConfigurator $container, ContainerBuilder $builder): void
    {
        $enabled = $config['enabled'] ?? ($builder->getParameter('kernel.environment') !== 'test');
        $clientSettings = array_intersect_key($config, array_flip(BackupRegistration::CLIENT_KEYS));
        $services = $container->services();
        $services->set('litebackup.doctrine_backups', DoctrineBackups::class)
            ->args([
                service('doctrine'),
                $config['connections'] ?? [],
                $clientSettings,
                param('kernel.environment'),
                $enabled,
            ]);
        $services->alias(DoctrineBackups::class, 'litebackup.doctrine_backups');
        $services->set('litebackup.start_command', StartCommand::class)
            ->args([service('litebackup.doctrine_backups')])
            ->tag('console.command');
        $services->set('litebackup.worker_backups', WorkerBackups::class)
            ->args([service('litebackup.doctrine_backups')])
            ->tag('kernel.event_listener', ['event' => ConsoleEvents::COMMAND, 'method' => 'registerBeforeConsuming']);
        // The hooks acquire before the firewall, the router, or a worker's registration opens a database.
        $services->set('litebackup.session_hooks', SessionHooks::class)
            ->args([
                service('doctrine'),
                $config['acquire'] ?? [],
                $config['drain_on_shutdown'] ?? false,
                $clientSettings,
                $enabled,
            ])
            ->tag('kernel.event_listener', ['event' => KernelEvents::REQUEST, 'method' => 'acquireBeforeRequest', 'priority' => 512])
            ->tag('kernel.event_listener', ['event' => ConsoleEvents::COMMAND, 'method' => 'acquireBeforeCommand', 'priority' => 512])
            ->tag('kernel.event_listener', ['event' => ConsoleEvents::TERMINATE, 'method' => 'drainAfterCommand', 'priority' => -512]);
    }
}
